package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/nib/types"
)

// The tools that read a session's artifact store.
const (
	ReadArtifactTool    = "read_artifact"
	SearchArtifactsTool = "search_artifacts"
)

// minArtifactPage is the smallest page read_artifact returns, whatever the
// configured output budget, so that paging always moves forward.
const minArtifactPage = 256

// searchExcerpt is how many bytes search_artifacts keeps on each side of a
// match in a long line, and of a long context line.
const searchExcerpt = 200

// ArtifactServerOptions configures StartArtifactMCPServer.
type ArtifactServerOptions struct {
	// Store returns the store to serve. It is asked on every request, because
	// a session can switch to another store after the server started.
	Store func() *ArtifactStore
	// Limits returns the tool-output limits. Only the byte budget applies: a
	// result is paged, never elided.
	Limits func() types.ToolOutputLimitsConfig
	// Read and Search select the tools to serve.
	Read, Search bool
}

type artifactServer struct{ opts ArtifactServerOptions }

// StartArtifactMCPServer serves an artifact store on its own, for a session
// that has no filesystem server whose read tool can open artifact://N.
//
// The server lists no tools while the store is empty.
func StartArtifactMCPServer(ctx context.Context, transport mcp.Transport, opts ArtifactServerOptions) error {
	server := mcp.NewServer(&mcp.Implementation{Name: "artifacts", Version: "v1.0.0"}, nil)
	a := &artifactServer{opts: opts}

	if opts.Read {
		mcp.AddTool(server, &mcp.Tool{
			Name: ReadArtifactTool,
			Description: "Read text that was saved under an artifact://N path, such as the full conversation from before a compaction. " +
				"Use it for every artifact://N path, also where a note tells you to use the read tool. " +
				"Returns numbered lines, one page at a time, and says how to get the next page.",
		}, a.read)
	}
	if opts.Search {
		mcp.AddTool(server, &mcp.Tool{
			Name: SearchArtifactsTool,
			Description: "Search the text saved under artifact://N paths, such as the full conversation from before a compaction. " +
				"Accepts a regex pattern (case-insensitive). Returns matching lines with 3 lines of context before and after, artifact paths, and line numbers.",
		}, a.search)
	}

	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				if st := opts.Store(); st == nil || st.Count() == 0 {
					return &mcp.ListToolsResult{Tools: []*mcp.Tool{}}, nil
				}
			}
			return next(ctx, method, req)
		}
	})
	return server.Run(ctx, transport)
}

// budget is the size of one result in bytes.
func (a *artifactServer) budget() int {
	return max(ResolveOutputLimits(a.opts.Limits()).Budget, minArtifactPage)
}

type readArtifactInput struct {
	Path   string `json:"path" jsonschema:"the artifact://N path to read"`
	Offset int    `json:"offset,omitempty" jsonschema:"optional line offset to start reading from (0-based)"`
	Limit  int    `json:"limit,omitempty" jsonschema:"optional maximum number of lines to read"`
	Column int    `json:"column,omitempty" jsonschema:"optional byte offset inside the first line, to continue a line too long for one page"`
}

func (a *artifactServer) read(_ context.Context, _ *mcp.CallToolRequest, in readArtifactInput) (*mcp.CallToolResult, any, error) {
	id, ok := ParseArtifactURI(strings.TrimSpace(in.Path))
	if !ok {
		return artifactError(fmt.Sprintf("%q is not an artifact path; expected artifact://N", in.Path)), nil, nil
	}
	var art *Artifact
	if st := a.opts.Store(); st != nil {
		art = st.Get(id)
	}
	if art == nil {
		return artifactError(fmt.Sprintf("artifact %d not found", id)), nil, nil
	}
	return textResult(artifactPage(art.Content, in, a.budget())), nil, nil
}

// artifactPage renders the numbered lines of content that in selects, up to
// about budget bytes, and a note that says how to go on when lines are left.
// A line longer than a page is cut, and the note gives the column to go on at.
func artifactPage(content string, in readArtifactInput, budget int) string {
	lines := strings.Split(content, "\n")
	start := max(in.Offset, 0)
	if start >= len(lines) {
		return fmt.Sprintf("[no line at offset %d; the artifact has %d lines]", start, len(lines))
	}
	end := len(lines)
	if in.Limit > 0 {
		end = min(end, start+in.Limit)
	}

	var b strings.Builder
	for i := start; i < end; i++ {
		line, column := lines[i], 0
		if i == start {
			column = runeStart(line, in.Column)
			line = line[column:]
		}
		room := budget - b.Len()
		if len(line) > room {
			if i > start {
				end = i
				break
			}
			cut := runeStart(line, room)
			fmt.Fprintf(&b, "%4d| %s\n[line %d is cut; continue with offset=%d and column=%d]", i+1, line[:cut], i+1, i, column+cut)
			return b.String()
		}
		fmt.Fprintf(&b, "%4d| %s\n", i+1, line)
	}
	if end < len(lines) {
		fmt.Fprintf(&b, "[lines %d-%d of %d; continue with offset=%d]", start+1, end, len(lines), end)
	}
	return b.String()
}

// runeStart clamps i to s and moves it back to the start of a UTF-8 sequence.
func runeStart(s string, i int) int {
	i = min(max(i, 0), len(s))
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

func (a *artifactServer) search(_ context.Context, _ *mcp.CallToolRequest, in searchArtifactsInput) (*mcp.CallToolResult, any, error) {
	st := a.opts.Store()
	if st == nil {
		return textResult("No artifacts available to search."), nil, nil
	}
	results, err := st.search(in.Pattern, excerpt)
	if err != nil {
		return artifactError("invalid regex pattern: " + err.Error()), nil, nil
	}
	if len(results) == 0 {
		return textResult("No matches found."), nil, nil
	}
	var b strings.Builder
	budget := a.budget()
	for i, r := range results {
		part := fmt.Sprintf("%s, line %d:\n%s\n", ArtifactURI(r.ID), r.Line, r.Text)
		if i > 0 && b.Len()+len(part) > budget {
			fmt.Fprintf(&b, "[%d more matches not shown; use a narrower pattern]", len(results)-i)
			break
		}
		b.WriteString(part)
	}
	return textResult(b.String()), nil, nil
}

// excerpt shortens a long line to the part around match, or to its start when
// it is a context line.
func excerpt(line string, match []int) string {
	if len(line) <= 2*searchExcerpt {
		return line
	}
	if match == nil {
		return line[:runeStart(line, searchExcerpt)] + " …"
	}
	from := runeStart(line, match[0]-searchExcerpt)
	to := runeStart(line, min(match[1], match[0]+searchExcerpt)+searchExcerpt)
	return fmt.Sprintf("… %s … [match at column %d of a %d-byte line]", line[from:to], match[0], len(line))
}

// artifactError is a failed call in the form of nib's other tools, which
// chat.ToolOutcome recognizes.
func artifactError(msg string) *mcp.CallToolResult {
	raw, _ := json.Marshal(map[string]any{"success": false, "error": msg}) // cannot fail: plain strings
	return textResult(string(raw))
}
