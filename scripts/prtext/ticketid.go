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

// maskTicketIDs returns lower-case text for the name check.
func maskTicketIDs(text string, _ *regexp.Regexp) string {
	return strings.ToLower(text)
}
