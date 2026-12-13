package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/cogito"
)

const (
	runCodeCalls = 32
	runCodeBytes = 64 << 10
)

type runCodeArgs struct {
	Code string `json:"code" jsonschema:"Synchronous JavaScript function body. Return a JSON value."`
}

type runCodeTool struct {
	ctx     context.Context
	session *Session
	turn    *turnApproval
	tools   []*mcp.Tool
}

// Use the same tool definitions for discovery, the reference and execution.
// Never resolve a name against a host, plugin or configured MCP server.
func (s *Session) runCodeDefinition(ctx context.Context, turn *turnApproval) cogito.ToolDefinitionInterface {
	t := &runCodeTool{ctx: ctx, session: s, turn: turn}
	var ref strings.Builder
	fmt.Fprintf(&ref, "Run JavaScript in a fresh VM. Return only the final JSON result (64 KiB). One second, up to %d independently approved calls. SDK methods take one object and return structured results.\n", runCodeCalls)
	if s.filesystem != nil {
		listCtx, cancel := context.WithTimeout(ctx, mcpListTimeout)
		defer cancel()
		if list, err := s.filesystem.ListTools(listCtx, nil); err == nil {
			for _, tool := range list.Tools {
				switch tool.Name {
				case "glob", "read", "grep":
					if !s.toolEnabled(tool.Name) {
						continue
					}
					input, err := json.Marshal(tool.InputSchema)
					if err != nil {
						continue
					}
					output, err := json.Marshal(tool.OutputSchema)
					if err != nil {
						continue
					}
					fmt.Fprintf(&ref, "sdk.%s(%s) -> %s\n%s\n", tool.Name, input, output, tool.Description)
					t.tools = append(t.tools, tool)
				}
			}
		}
	}
	return cogito.NewToolDefinition[map[string]any](t, runCodeArgs{}, "run_code", ref.String())
}

func (t *runCodeTool) invoke(ctx context.Context, name, arguments string) ([]byte, error) {
	var args map[string]any
	if json.Unmarshal([]byte(arguments), &args) != nil || args == nil {
		return nil, errors.New("expected an argument object")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, errors.New("invalid arguments")
	}
	req := ToolCallRequest{Name: name, Arguments: string(raw), Reasoning: "Called by run_code", FromRunCode: true}
	if !t.session.decideToolCallForTurn(req, t.turn).Approved {
		return nil, errors.New("SDK call denied")
	}
	// A synchronous approval callback can outlive the VM deadline.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res, err := t.session.filesystem.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || res.IsError || res.StructuredContent == nil {
		return nil, errors.New("SDK tool failed")
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil || len(data) > runCodeBytes {
		return nil, errors.New("invalid or oversized SDK result")
	}
	return data, nil
}

func (t *runCodeTool) Run(args map[string]any) (string, any, error) {
	code, ok := args["code"].(string)
	if !ok || code == "" {
		return "", nil, errors.New("expected JavaScript in code")
	}
	ctx, cancel := context.WithTimeout(t.ctx, time.Second)
	defer cancel()
	vm := goja.New()
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	vm.SetMaxCallStackSize(256)
	stop := context.AfterFunc(ctx, func() { vm.Interrupt(ctx.Err()) })
	defer stop()

	// Only JSON crosses the bridge. Never expose Go objects or host errors.
	jsonObject := vm.Get("JSON").ToObject(vm)
	parse, _ := goja.AssertFunction(jsonObject.Get("parse"))
	stringify, _ := goja.AssertFunction(jsonObject.Get("stringify"))
	sdk := vm.NewObject()
	remaining := runCodeCalls
	for _, tool := range t.tools {
		err := sdk.Set(tool.Name, func(call goja.FunctionCall) goja.Value {
			if remaining == 0 || ctx.Err() != nil {
				panic(vm.NewTypeError("SDK budget exhausted"))
			}
			remaining--
			if len(call.Arguments) != 1 {
				panic(vm.NewTypeError("expected one argument object"))
			}
			value, err := stringify(goja.Undefined(), call.Arguments[0])
			// A nested JS getter can consume the pending interrupt.
			// Rearm it before returning control to the script.
			if ctx.Err() != nil {
				vm.Interrupt(ctx.Err())
				return goja.Undefined()
			}
			input, ok := value.(goja.String)
			if err != nil || !ok || input.Length() > runCodeBytes {
				panic(vm.NewTypeError("invalid SDK arguments"))
			}
			data, err := t.invoke(ctx, tool.Name, input.String())
			if err != nil {
				panic(vm.NewTypeError("%s", err))
			}
			result, err := parse(goja.Undefined(), vm.ToValue(string(data)))
			if err != nil {
				panic(vm.NewTypeError("invalid SDK result"))
			}
			return result
		})
		if err != nil {
			return "", nil, err
		}
	}
	if err := vm.Set("sdk", sdk); err != nil {
		return "", nil, err
	}
	if err := vm.Set("body", code); err != nil {
		return "", nil, err
	}
	result, err := vm.RunString(`JSON.stringify(Function('"use strict";\n'+body)())`)
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if err != nil {
		// Exception values can be arbitrarily large or have custom toString.
		return "", nil, errors.New("JavaScript or SDK call failed")
	}
	out, ok := result.(goja.String)
	if !ok || out.Length() > runCodeBytes || len(out.String()) > runCodeBytes || !json.Valid([]byte(out.String())) {
		return "", nil, errors.New("return a JSON value up to 64 KiB")
	}
	return out.String(), nil, nil
}
