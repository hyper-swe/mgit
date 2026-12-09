package service

import (
	"fmt"
	"strings"

	"github.com/hyper-swe/mgit/internal/model"
)

// DefaultUnifiedContext is the number of unchanged lines shown around each
// change when no context is requested, as in git. Refs: HSWE-17.82.3, FR-11
const DefaultUnifiedContext = 3

// FormatOption adjusts how FormatUnified renders hunks.
// Refs: HSWE-17.82.3
type FormatOption func(*formatOptions)

type formatOptions struct {
	context int
}

// WithContext sets the number of unchanged lines shown around each change.
// A negative value is treated as zero; callers validate user input first.
// Refs: HSWE-17.82.3, FR-11
func WithContext(n int) FormatOption {
	return func(o *formatOptions) {
		if n < 0 {
			n = 0
		}
		o.context = n
	}
}

// diffLine is one line of a stored hunk with its position on each side.
type diffLine struct {
	prefix  byte
	text    string
	oldLine int
	newLine int
}

// displayHunk is one rendered hunk: a git range header and its lines.
type displayHunk struct {
	header string
	body   string
}

// parseHunkLines numbers every line of a stored hunk. The store keeps a
// whole-file hunk whose lines carry a ' ', '+' or '-' prefix; any other first
// byte is treated as unchanged text so nothing is dropped from the display.
func parseHunkLines(h model.Hunk) []diffLine {
	start := h.LineStart
	if start < 1 {
		start = 1
	}
	oldNo, newNo := start, start
	var lines []diffLine
	for _, raw := range strings.SplitAfter(h.Content, "\n") {
		if raw == "" {
			continue
		}
		ln := diffLine{prefix: raw[0], text: raw[1:], oldLine: oldNo, newLine: newNo}
		switch ln.prefix {
		case '+':
			newNo++
		case '-':
			oldNo++
		default:
			ln.prefix = ' '
			if raw[0] != ' ' {
				ln.text = raw
			}
			oldNo++
			newNo++
		}
		lines = append(lines, ln)
	}
	return lines
}

// splitHunk turns one stored hunk into git-style hunks that show n unchanged
// lines around each change. Changes separated by at most 2n unchanged lines
// share a hunk, as in git. A hunk with no change renders nothing.
// Refs: HSWE-17.82.3, FR-11
func splitHunk(h model.Hunk, n int) []displayHunk {
	lines := parseHunkLines(h)
	var out []displayHunk
	first, last := -1, -1
	flush := func() {
		if first < 0 {
			return
		}
		from := max(first-n, 0)
		to := min(last+n, len(lines)-1)
		out = append(out, renderHunk(lines[from:to+1]))
	}
	for i, ln := range lines {
		if ln.prefix == ' ' {
			continue
		}
		if first >= 0 && i-last-1 > 2*n {
			flush()
			first = -1
		}
		if first < 0 {
			first = i
		}
		last = i
	}
	flush()
	return out
}

// renderHunk writes the git range header and the prefixed lines of a window.
func renderHunk(window []diffLine) displayHunk {
	oldStart, newStart := window[0].oldLine, window[0].newLine
	var oldCount, newCount int
	var b strings.Builder
	for _, ln := range window {
		if ln.prefix != '+' {
			oldCount++
		}
		if ln.prefix != '-' {
			newCount++
		}
		b.WriteByte(ln.prefix)
		b.WriteString(ln.text)
		if !strings.HasSuffix(ln.text, "\n") {
			b.WriteByte('\n')
		}
	}
	header := fmt.Sprintf("@@ -%s +%s @@", hunkRange(oldStart, oldCount), hunkRange(newStart, newCount))
	return displayHunk{header: header, body: b.String()}
}

// hunkRange formats one side of a hunk header the way git does: a count of
// one is omitted, and an empty side names the line before it.
func hunkRange(start, count int) string {
	switch count {
	case 0:
		return fmt.Sprintf("%d,0", start-1)
	case 1:
		return fmt.Sprintf("%d", start)
	default:
		return fmt.Sprintf("%d,%d", start, count)
	}
}
