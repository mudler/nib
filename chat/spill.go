package chat

import (
	"github.com/mudler/cogito"
	"github.com/mudler/nib/mcp"
)

type spillReadArgs struct {
	URI     string `json:"uri" jsonschema:"artifact://N from a capped tool result"`
	Offset  int    `json:"offset,omitempty" jsonschema:"zero-based byte offset"`
	Limit   int    `json:"limit,omitempty" jsonschema:"bytes to read (maximum 16384)"`
	Pattern string `json:"pattern,omitempty" jsonschema:"start at the next match of this case-insensitive regular expression"`
}

type spillReadTool struct{ store *mcp.ArtifactStore }

func (t spillReadTool) Run(args map[string]any) (string, any, error) {
	value := func(key string) int {
		if v, ok := args[key].(int); ok {
			return v
		}
		v, _ := argInt(args, key)
		return v
	}
	result, err := t.store.ReadSpill(argStr(args, "uri"), value("offset"), value("limit"), argStr(args, "pattern"))
	if err != nil {
		return "spill_read failed: " + err.Error(), nil, nil
	}
	return result, nil, nil
}

func spillReadToolDefinition(store *mcp.ArtifactStore) cogito.ToolDefinitionInterface {
	return cogito.NewToolDefinition[map[string]any](&spillReadTool{store}, spillReadArgs{}, "spill_read",
		"Page through a saved tool result by artifact://N URI, or search for a pattern from a byte offset. Use the returned next offset to continue.")
}

func (s *Session) limitResult(preview, full, name string) string {
	return mcp.LimitResult(preview, full, name, mcp.ResolveOutputLimits(s.outputLimitsConfig()), s.artifacts)
}
