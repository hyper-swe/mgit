package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

// prefixRE is a ticket-id prefix as the prefix file may carry it.
var prefixRE = regexp.MustCompile(`^[A-Za-z]{2,8}$`)

// loadTicketIDs reads the prefix file, one prefix per line with blank lines
// and # comments skipped, and returns the pattern of a ticket id that carries
// one of them. A missing file or one with no prefix gives no pattern, so
// nothing is skipped and the check is at its strictest. A line that is not a
// prefix is refused by number, never echoed.
func loadTicketIDs(path string) (*regexp.Regexp, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the prefix file path is the operator's argument
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the ticket prefixes %s: %w", path, err)
	}
	var prefixes []string
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !prefixRE.MatchString(line) {
			return nil, fmt.Errorf("%s line %d is not a ticket prefix of 2 to 8 letters", path, i+1)
		}
		prefixes = append(prefixes, strings.ToLower(line))
	}
	return ticketIDPattern(prefixes), nil
}

// ticketIDPattern matches, in lower-case text, one of the prefixes, a hyphen
// and a number with at least one dot. No prefixes, no pattern: an empty
// alternation would match a bare number.
func ticketIDPattern(prefixes []string) *regexp.Regexp {
	if len(prefixes) == 0 {
		return nil
	}
	return regexp.MustCompile(`(?:` + strings.Join(prefixes, "|") + `)-[0-9]+(?:\.[0-9]+)+`)
}

// maskTicketIDs returns text in lower case with every whole ticket id
// replaced by a space, for the name check. An id that is part of a longer
// token, glued to a letter or digit directly or across a hyphen or an
// underscore, is left as it is and read like any other text.
func maskTicketIDs(text string, ids *regexp.Regexp) string {
	lower := strings.ToLower(text)
	if ids == nil {
		return lower
	}
	var out strings.Builder
	last := 0
	for _, loc := range ids.FindAllStringIndex(lower, -1) {
		if runsOn(lower, loc[0]-1, -1) || runsOn(lower, loc[1], 1) {
			continue
		}
		out.WriteString(lower[last:loc[0]])
		out.WriteByte(' ')
		last = loc[1]
	}
	out.WriteString(lower[last:])
	return out.String()
}

// runsOn reports whether the token continues at text[i], looking in the
// direction step: a letter or digit there, or a hyphen or underscore with a
// letter or digit beyond it.
func runsOn(text string, i, step int) bool {
	if i >= 0 && i < len(text) && (text[i] == '-' || text[i] == '_') {
		i += step
	}
	return i >= 0 && i < len(text) && isAlnum(text[i])
}
