package mcp

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// ReadSpill pages through one session artifact. A pattern moves the start of
// the page to the next match so even a single long line can be searched.
func (s *ArtifactStore) ReadSpill(uri string, offset, limit int, pattern string) (string, error) {
	id, ok := ParseArtifactURI(uri)
	if !ok || s == nil {
		return "", fmt.Errorf("expected a session artifact://N URI")
	}
	if offset < 0 || limit < 0 {
		return "", fmt.Errorf("offset and limit must be nonnegative")
	}
	if limit == 0 || limit > defaultBudget {
		limit = defaultBudget
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	a := s.items[id]
	if a == nil {
		return "", fmt.Errorf("artifact not found in this session")
	}
	var source io.ReadSeeker = strings.NewReader(a.Content)
	if path := s.files[id]; path != "" {
		f, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("artifact unavailable")
		}
		defer f.Close()
		source = f
	}
	total, err := source.Seek(0, io.SeekEnd)
	if err != nil {
		return "", fmt.Errorf("cannot read artifact")
	}
	start := int64(offset)
	if start >= total {
		return "End of artifact.", nil
	}
	if _, err := source.Seek(start, io.SeekStart); err != nil {
		return "", fmt.Errorf("invalid offset")
	}
	if pattern != "" {
		re, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			return "", fmt.Errorf("invalid search pattern: %w", err)
		}
		match := re.FindReaderIndex(bufio.NewReader(source))
		if match == nil {
			return "No match.", nil
		}
		start += int64(match[0])
		if _, err := source.Seek(start, io.SeekStart); err != nil {
			return "", fmt.Errorf("invalid match offset")
		}
	}
	data, err := io.ReadAll(io.LimitReader(source, int64(limit+utf8.UTFMax)))
	if err != nil {
		return "", fmt.Errorf("cannot read artifact")
	}
	if len(data) > 0 && !utf8.RuneStart(data[0]) {
		return "", fmt.Errorf("offset is inside a UTF-8 character")
	}
	n := min(limit, len(data))
	for n < len(data) && n > 0 && !utf8.RuneStart(data[n]) {
		n--
	}
	if n == 0 {
		_, n = utf8.DecodeRune(data)
	}
	end := start + int64(n)
	return fmt.Sprintf("%s bytes %d..%d of %d (next offset %d)\n%s", uri, start, end, total, end, data[:n]), nil
}

// spillStream collects output that would otherwise be discarded by bounded
// producers. The producer serializes writes and finishes the stream once.
type spillStream struct {
	store *ArtifactStore
	file  *os.File
	err   error
	size  int
}

func (w *spillStream) write(p []byte) {
	if w.store == nil || w.err != nil {
		return
	}
	if w.file == nil {
		w.store.mu.Lock()
		w.file, w.err = w.store.create()
		w.store.mu.Unlock()
		if w.err != nil {
			return
		}
	}
	_, w.err = w.file.Write(p)
	w.size += len(p)
}

func (w *spillStream) finish(tool string, limits OutputLimits) string {
	if w.file == nil {
		return ""
	}
	path := w.file.Name()
	err := w.file.Close()
	w.file = nil
	if err != nil || w.err != nil || limits.Disabled || limits.ArtifactSpillThreshold <= 0 || w.size < limits.ArtifactSpillThreshold {
		_ = os.Remove(path)
		return ""
	}
	s := w.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || filepath.Dir(path) != s.dir {
		_ = os.Remove(path)
		return ""
	}
	id := s.nextID.Add(1)
	s.items[id] = &Artifact{ID: id, Tool: tool, CreatedAt: time.Now()}
	s.files[id] = path
	return fmt.Sprintf(artifactSpillNotice, ArtifactURI(id))
}
