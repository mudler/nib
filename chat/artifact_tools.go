package chat

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/xlog"

	wizmcp "github.com/mudler/nib/mcp"
)

// servesArtifactTool reports whether the session itself serves name, one of
// the tools that read its artifact store.
//
// nib's filesystem server opens artifact://N with its read tool and has its
// own search_artifacts, so a session with that server needs neither. A program
// that embeds nib with only its own tools has no such server, and the host's
// file tools cannot open the path.
//
// BuiltinTools applies to both names as to every built-in, and a tool of the
// same name from a host or an MCP server replaces nib's.
func (s *Session) servesArtifactTool(name string) bool {
	switch name {
	case wizmcp.ReadArtifactTool:
		if s.readsArtifactsAsFiles() {
			return false
		}
	case wizmcp.SearchArtifactsTool:
		if s.filesystem != nil {
			return false
		}
	default:
		return false
	}
	s.provenanceMu.Lock()
	replaced := s.replacedTools[name]
	s.provenanceMu.Unlock()
	return !replaced && s.toolEnabled(name)
}

// readsArtifactsAsFiles reports whether the model has the read tool of nib's
// filesystem server.
func (s *Session) readsArtifactsAsFiles() bool {
	return s.filesystem != nil && s.toolEnabled("read")
}

// isReadOnly reports whether the call only observes state: IsReadOnly, plus the
// artifact tools this session serves. Those are not in the shared table,
// because a tool of another server may have the same name and do anything.
func (s *Session) isReadOnly(req ToolCallRequest) bool {
	return s.servesArtifactTool(req.Name) || IsReadOnly(req.Name, req.Arguments, s.readOnlyCommands)
}

// minArtifactWindow is the smallest context window, in tokens, in which the
// artifact tools are offered. Their schemas take about 300 tokens of every
// request. In a small window that can leave no room for the reply, and then
// every turn after the first compaction fails.
const minArtifactWindow = 8192

// roomForArtifactTools reports whether the model's window is large enough for
// the artifact tools, or not known.
func (s *Session) roomForArtifactTools() bool {
	w := s.contextWindow()
	return w <= 0 || w >= minArtifactWindow
}

// artifactPageBudget is the size in bytes of one result of the artifact tools:
// the tool output budget, but at most an eighth of the context window.
func (s *Session) artifactPageBudget() int {
	budget := wizmcp.ResolveOutputLimits(s.outputLimitsConfig()).Budget
	if w := s.contextWindow(); w > 0 {
		budget = min(budget, w/8*4) // four bytes per token
	}
	return budget
}

// offersArtifactTool is servesArtifactTool for the current model.
func (s *Session) offersArtifactTool(name string) bool {
	return s.servesArtifactTool(name) && s.roomForArtifactTools()
}

// startArtifactServer connects the server of the artifact tools this session
// serves, if any. The server lists them only while the store has content, and
// cogito lists tools before every request. So a chat that never compacts sends
// the same prompt as without them. The tool list changes once, with the first
// compaction, which rewrites the prompt anyway.
func (s *Session) startArtifactServer() {
	opts := wizmcp.ArtifactServerOptions{
		Store:  s.ArtifactStore,
		Offer:  s.roomForArtifactTools,
		Budget: s.artifactPageBudget,
		Read:   s.servesArtifactTool(wizmcp.ReadArtifactTool),
		Search: s.servesArtifactTool(wizmcp.SearchArtifactsTool),
	}
	if !opts.Read && !opts.Search {
		return
	}
	serverT, clientT := mcp.NewInMemoryTransports()
	go func() {
		if err := wizmcp.StartArtifactMCPServer(s.ctx, serverT, opts); err != nil && s.ctx.Err() == nil {
			xlog.Warn("artifact MCP server error", "error", err)
		}
	}()
	sess, err := s.mcpClient.Connect(s.ctx, clientT, nil)
	if err != nil {
		xlog.Warn("cannot serve the artifact tools", "error", err)
		return
	}
	s.artifactClient = sess
}

// noteArtifactToolOwner records that sess, which is neither nib's filesystem
// server nor its artifact server, offers a tool named like an artifact tool.
// cogito keeps the first tool of a name, and the artifact server comes last.
func (s *Session) noteArtifactToolOwner(sess *mcp.ClientSession, name string) {
	if name != wizmcp.ReadArtifactTool && name != wizmcp.SearchArtifactsTool {
		return
	}
	if sess == s.artifactClient || sess == s.filesystem {
		return
	}
	s.provenanceMu.Lock()
	defer s.provenanceMu.Unlock()
	if s.replacedTools == nil {
		s.replacedTools = make(map[string]bool)
	}
	s.replacedTools[name] = true
}

// artifactPointer is uri followed by how the model reads it, naming only tools
// this session offers. It is "" when none of them can read it: a path that
// nothing opens only makes the model try it with a tool that refuses it.
func (s *Session) artifactPointer(uri string) string {
	reader := ""
	switch {
	case s.readsArtifactsAsFiles():
		reader = "read"
	case s.offersArtifactTool(wizmcp.ReadArtifactTool):
		reader = wizmcp.ReadArtifactTool
	}
	search := s.offersArtifactTool(wizmcp.SearchArtifactsTool) ||
		(s.filesystem != nil && s.toolEnabled(wizmcp.SearchArtifactsTool))

	page := "use the " + reader + " tool with this path to page through it"
	find := "use " + wizmcp.SearchArtifactsTool + " to search for specific content"
	switch {
	case reader != "" && search:
		return uri + " — " + page + ", or " + find
	case reader != "":
		return uri + " — " + page
	case search:
		return uri + " — " + find
	}
	return ""
}
