package mcp

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Following the notes reads every byte of an artifact exactly once, whatever
// the line lengths, and no page is much larger than the budget.
func TestArtifactPagesCoverTheWholeContent(t *testing.T) {
	long := strings.Repeat("é", 700) // two bytes per character, so a cut can fall inside one
	content := "first\n\n" + long + "\n" + strings.Repeat("short line\n", 60) + long + "x"
	next := regexp.MustCompile(`offset=(\d+)(?: and column=(\d+))?\]$`)
	const budget = 300

	var got strings.Builder
	in := readArtifactInput{}
	for range 1000 {
		page := artifactPage(content, in, budget)
		if len(page) > budget+100 {
			t.Fatalf("page of %d bytes for a budget of %d", len(page), budget)
		}
		m := next.FindStringSubmatch(page)
		body := strings.TrimSuffix(page, "\n")
		if m != nil {
			body = page[:strings.LastIndex(page, "\n[")]
		}
		for i, line := range strings.Split(body, "\n") {
			_, text, ok := strings.Cut(line, "| ")
			if !ok {
				t.Fatalf("line without a number: %q", line)
			}
			if i > 0 {
				got.WriteString("\n")
			}
			got.WriteString(text)
		}
		if m == nil {
			if got.String() != content {
				t.Fatalf("read %d bytes, want the %d of the artifact", got.Len(), len(content))
			}
			return
		}
		offset, _ := strconv.Atoi(m[1])
		column, _ := strconv.Atoi(m[2])
		if offset != in.Offset && column == 0 {
			got.WriteString("\n") // the page ended at a line end
		}
		in = readArtifactInput{Offset: offset, Column: column}
	}
	t.Fatal("the notes never reached the end")
}

func TestArtifactPageHonorsOffsetAndLimit(t *testing.T) {
	got := artifactPage("a\nb\nc\nd", readArtifactInput{Offset: 1, Limit: 2}, 1000)
	if want := "   2| b\n   3| c\n[lines 2-3 of 4; continue with offset=3]"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := artifactPage("a\nb", readArtifactInput{Offset: 9}, 1000); !strings.Contains(got, "has 2 lines") {
		t.Errorf("past the end: %q", got)
	}
}

// A match inside a long line is shown with the column read_artifact needs.
func TestSearchExcerptKeepsTheMatch(t *testing.T) {
	line := strings.Repeat("a", 5000) + "NEEDLE" + strings.Repeat("b", 5000)
	st := NewArtifactStore()
	st.Save("compaction", line)
	res, err := st.search("needle", excerpt)
	if err != nil || len(res) != 1 {
		t.Fatalf("search = %v, %v", res, err)
	}
	if got := res[0].Text; !strings.Contains(got, "NEEDLE") || !strings.Contains(got, fmt.Sprintf("column %d", 5000)) || len(got) > 600 {
		t.Errorf("excerpt = %q", got)
	}
}
