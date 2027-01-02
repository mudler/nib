package mcp

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ArtifactStore is a session-scoped store for tool output that was too large
// to return inline. When a tool result exceeds the spill threshold, the full
// output is saved here and the model gets a head+tail slice plus an
// artifact://N reference. Files live in a private directory until Close or
// Replace. Snapshot and Restore keep recorded sessions portable.
type ArtifactStore struct {
	nextID atomic.Int64
	mu     sync.RWMutex
	items  map[int64]*Artifact
	files  map[int64]string
	root   string
	dir    string
	closed bool
}

// Artifact is one piece of spilled tool output.
type Artifact struct {
	ID        int64
	Tool      string // "bash", "read", "grep", etc.
	CreatedAt time.Time
	Content   string
}

// NewArtifactStore creates an empty artifact store.
func NewArtifactStore() *ArtifactStore {
	return NewArtifactStoreIn("")
}

// NewArtifactStoreIn keeps private spill files under the session root.
// An empty root uses the system temporary directory.
func NewArtifactStoreIn(root string) *ArtifactStore {
	s := &ArtifactStore{root: root, items: make(map[int64]*Artifact), files: make(map[int64]string)}
	s.nextID.Store(0)
	return s
}

// Save stores content as a new artifact and returns its artifact:// URI.
func (s *ArtifactStore) Save(tool, content string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID.Add(1)
	s.put(Artifact{ID: id, Tool: tool, CreatedAt: time.Now(), Content: content})
	return ArtifactURI(id)
}

// put runs under the write lock. Keep the original in memory on a disk
// error so an advertised URI is still readable.
func (s *ArtifactStore) put(a Artifact) {
	if path := s.files[a.ID]; path != "" {
		_ = os.Remove(path)
		delete(s.files, a.ID)
	}
	if f, err := s.create(); err == nil {
		_, writeErr := f.WriteString(a.Content)
		closeErr := f.Close()
		if writeErr == nil && closeErr == nil {
			s.files[a.ID] = f.Name()
			a.Content = ""
		} else {
			_ = os.Remove(f.Name())
		}
	}
	s.items[a.ID] = &a
}

func (s *ArtifactStore) create() (*os.File, error) {
	if s.closed {
		return nil, os.ErrClosed
	}
	if s.dir == "" {
		if s.root != "" {
			if err := os.MkdirAll(s.root, 0700); err != nil {
				return nil, err
			}
		}
		dir, err := os.MkdirTemp(s.root, "nib-artifacts-*")
		if err != nil {
			return nil, err
		}
		s.dir = dir
	}
	return os.CreateTemp(s.dir, "output-*")
}

// Close removes the store's private files. Call after the last snapshot.
func (s *ArtifactStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	clear(s.items)
	clear(s.files)
	return os.RemoveAll(s.dir)
}

// load runs under a read lock. Paths come only from create, never tool input.
func (s *ArtifactStore) load(id int64) *Artifact {
	a := s.items[id]
	if a == nil {
		return nil
	}
	cp := *a
	if path := s.files[id]; path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		cp.Content = string(b)
	}
	return &cp
}

// Get retrieves an artifact by ID. Returns nil if not found.
func (s *ArtifactStore) Get(id int64) *Artifact {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.load(id)
}

// Snapshot returns a copy of every stored artifact, ordered by ID. A recorded
// session keeps it, so a resume can Restore the same artifact:// URIs.
func (s *ArtifactStore) Snapshot() []Artifact {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Artifact, 0, len(s.items))
	for id := range s.items {
		if a := s.load(id); a != nil {
			out = append(out, *a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Restore adds items under their own IDs, replacing any artifact with the
// same ID, and moves the ID counter past the highest one, so a later Save
// never reuses a restored URI. Items with an ID below 1 are skipped: no
// artifact:// URI can name them.
func (s *ArtifactStore) Restore(items []Artifact) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restore(items)
}

func (s *ArtifactStore) restore(items []Artifact) {
	for _, a := range items {
		if a.ID < 1 {
			continue
		}
		s.put(a)
		for {
			cur := s.nextID.Load()
			if cur >= a.ID || s.nextID.CompareAndSwap(cur, a.ID) {
				break
			}
		}
	}
}

// Replace drops every stored artifact and restores items in their place, for
// a store that outlives one session: a resumed session must not see the
// artifacts of the session it replaced. The ID counter never moves back, so
// a URI handed out before the replace never names a different artifact.
func (s *ArtifactStore) Replace(items []Artifact) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = os.RemoveAll(s.dir)
	s.dir = ""
	clear(s.files)
	clear(s.items)
	s.restore(items)
}

// Count returns the number of stored artifacts.
func (s *ArtifactStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

// ArtifactURI formats an artifact ID as an artifact:// URI.
func ArtifactURI(id int64) string {
	// "artifact://1" — the read tool recognizes this path and serves
	// the stored content, with the same budget and paging as a file.
	return formatArtifactURI(id)
}

// SearchResult is a single match from ArtifactStore.Search.
type SearchResult struct {
	ID   int64  // artifact ID
	Line int    // 1-indexed line number of the match within the artifact
	Text string // rendered snippet: context lines + matching line + context lines
}

// Search returns matching lines from all artifacts, sorted by artifact ID then
// line number. The pattern is a Go regular expression, matched case-insensitive.
// Each result includes 3 lines of context before and after the matching line.
// Results are capped at 50 matches.
func (s *ArtifactStore) Search(pattern string) ([]SearchResult, error) {
	return s.search(pattern, func(line string, _ []int) string { return line })
}

// search is Search with show, which renders each line of a snippet. show gets
// the byte range of the match in the matching line, and nil for a context line.
func (s *ArtifactStore) search(pattern string, show func(line string, match []int) string) ([]SearchResult, error) {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	// Collect and sort artifact IDs for deterministic ordering.
	ids := make([]int64, 0, len(s.items))
	for id := range s.items {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	var results []SearchResult
	for _, id := range ids {
		if len(results) >= 50 {
			break
		}
		a := s.load(id)
		if a == nil {
			continue
		}
		content := a.Content
		lines := strings.Split(content, "\n")
		for idx, line := range lines {
			if len(results) >= 50 {
				break
			}
			match := re.FindStringIndex(line)
			if match == nil {
				continue
			}
			lineNum := idx + 1 // 1-indexed

			startCtx := idx - 3
			if startCtx < 0 {
				startCtx = 0
			}
			endCtx := idx + 3
			if endCtx >= len(lines) {
				endCtx = len(lines) - 1
			}

			var b strings.Builder
			for j := startCtx; j <= endCtx; j++ {
				n := j + 1 // 1-indexed
				if j == idx {
					fmt.Fprintf(&b, "%d> %s\n", n, show(lines[j], match))
				} else {
					fmt.Fprintf(&b, "%d| %s\n", n, show(lines[j], nil))
				}
			}

			results = append(results, SearchResult{
				ID:   id,
				Line: lineNum,
				Text: b.String(),
			})
		}
	}

	return results, nil
}
