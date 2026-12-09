package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/hyper-swe/mgit/internal/model"
)

// wholeFileHunk builds the hunk the store produces for a file of n lines
// ("line1".."lineN"): one hunk starting at line 1 that carries every line,
// unchanged lines prefixed with a space. Each line number in changed is
// rendered as a removal of the old line followed by an addition of its
// replacement. The case data is built here from line numbers, not from the
// splitter under test.
func wholeFileHunk(n int, changed ...int) model.Hunk {
	set := map[int]bool{}
	for _, c := range changed {
		set[c] = true
	}
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if set[i] {
			fmt.Fprintf(&b, "-line%d\n+LINE%d\n", i, i)
			continue
		}
		fmt.Fprintf(&b, " line%d\n", i)
	}
	return model.Hunk{LineStart: 1, LinesAdded: len(changed), LinesRemoved: len(changed), Content: b.String()}
}

// contextBlock renders the expected hunk body for lines from..to of the
// fixture with the given changed lines.
func contextBlock(from, to int, changed ...int) string {
	set := map[int]bool{}
	for _, c := range changed {
		set[c] = true
	}
	var b strings.Builder
	for i := from; i <= to; i++ {
		if set[i] {
			fmt.Fprintf(&b, "-line%d\n+LINE%d\n", i, i)
			continue
		}
		fmt.Fprintf(&b, " line%d\n", i)
	}
	return b.String()
}

// A one-line edit must render as one hunk with three context lines on each
// side and real line numbers, never the whole file. Refs: HSWE-17.82.3, FR-11
func TestFormatUnified_OneLineEdit_ThreeLinesOfContext(t *testing.T) {
	tests := []struct {
		name     string
		lines    int
		changed  []int
		want     []string
		excluded []string
	}{
		{
			name:     "single_edit_mid_file",
			lines:    30,
			changed:  []int{15},
			want:     []string{"@@ -12,7 +12,7 @@\n" + contextBlock(12, 18, 15)},
			excluded: []string{" line11\n", " line19\n", " line1\n", " line30\n"},
		},
		{
			name:     "two_edits_far_apart_two_hunks",
			lines:    30,
			changed:  []int{5, 25},
			want:     []string{"@@ -2,7 +2,7 @@\n" + contextBlock(2, 8, 5), "@@ -22,7 +22,7 @@\n" + contextBlock(22, 28, 25)},
			excluded: []string{" line1\n", " line9\n", " line21\n", " line29\n"},
		},
		{
			name:     "two_edits_within_six_lines_merge",
			lines:    30,
			changed:  []int{10, 16},
			want:     []string{"@@ -7,13 +7,13 @@\n" + contextBlock(7, 19, 10, 16)},
			excluded: []string{" line6\n", " line20\n"},
		},
		{
			name:     "gap_of_six_unchanged_lines_merges",
			lines:    30,
			changed:  []int{10, 17},
			want:     []string{"@@ -7,14 +7,14 @@\n" + contextBlock(7, 20, 10, 17)},
			excluded: []string{" line6\n", " line21\n"},
		},
		{
			name:     "gap_of_seven_unchanged_lines_splits",
			lines:    30,
			changed:  []int{10, 18},
			want:     []string{"@@ -7,7 +7,7 @@\n" + contextBlock(7, 13, 10), "@@ -15,7 +15,7 @@\n" + contextBlock(15, 21, 18)},
			excluded: []string{" line14\n", " line6\n", " line22\n"},
		},
		{
			name:     "edit_on_first_line_clamps_at_start",
			lines:    10,
			changed:  []int{1},
			want:     []string{"@@ -1,4 +1,4 @@\n" + contextBlock(1, 4, 1)},
			excluded: []string{" line5\n"},
		},
		{
			name:     "edit_on_last_line_clamps_at_end",
			lines:    10,
			changed:  []int{10},
			want:     []string{"@@ -7,4 +7,4 @@\n" + contextBlock(7, 10, 10)},
			excluded: []string{" line6\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ds := &DiffService{}
			out := ds.FormatUnified([]model.FileDiff{{
				Path: "f.txt", Operation: model.DiffModified, OldHash: "11112222", NewHash: "33334444",
				Hunks: []model.Hunk{wholeFileHunk(tt.lines, tt.changed...)},
			}})
			for _, w := range tt.want {
				assert.Contains(t, out, w)
			}
			assert.Equal(t, len(tt.want), strings.Count(out, "\n@@ "), "hunk count\n%s", out)
			for _, x := range tt.excluded {
				assert.NotContains(t, out, x)
			}
		})
	}
}

// Added and deleted files use git's empty-side hunk headers. Refs: HSWE-17.82.3
func TestFormatUnified_AddedAndDeletedFile_GitHeaders(t *testing.T) {
	tests := []struct {
		name    string
		op      model.DiffOperation
		content string
		header  string
	}{
		{name: "added", op: model.DiffAdded, content: "+a\n+b\n+c\n", header: "@@ -0,0 +1,3 @@\n+a\n+b\n+c\n"},
		{name: "deleted", op: model.DiffDeleted, content: "-a\n-b\n-c\n", header: "@@ -1,3 +0,0 @@\n-a\n-b\n-c\n"},
		{name: "added_one_line", op: model.DiffAdded, content: "+a\n", header: "@@ -0,0 +1 @@\n+a\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ds := &DiffService{}
			out := ds.FormatUnified([]model.FileDiff{{
				Path: "f.txt", Operation: tt.op,
				Hunks: []model.Hunk{{LineStart: 1, Content: tt.content}},
			}})
			assert.Contains(t, out, tt.header)
		})
	}
}
