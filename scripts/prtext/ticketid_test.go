package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The prefixes and names here are made up. idName is what the whole-token form
// derives from a dotted id: its prefix and first number, the hyphen dropped.
const (
	idPrefix    = "qkv"
	otherPrefix = "wvz"
	idName      = idPrefix + "41"
	otherName   = otherPrefix + "41"
)

func idLists() lists {
	l := testLists()
	l.names[digest(idName)] = true
	l.names[digest(otherName)] = true
	l.names[digest("x"+idName)] = true
	l.ticketIDs = ticketIDPattern([]string{idPrefix})
	return l
}

func nameHit(text string) bool {
	for _, h := range judge([]version{{Field: "description", Rev: "as written", At: cutoff, Text: text}}, idLists(), cutoff) {
		if h.Class == "name" {
			return true
		}
	}
	return false
}

// A dotted id with a listed prefix is not read as a name. The same token on
// its own still is, and so is every other shape: no dot, a prefix that is not
// in the set, or an id that is part of a longer token.
func TestJudge_ADottedTicketIDIsNotReadAsAName(t *testing.T) {
	id := idPrefix + "-41.7.2"
	// the made-up name in its underscore spelling is one token only as a whole
	// whitespace word, so it must stay a word of its own beside a masked id
	underscored := strings.ReplaceAll(testName, "-", "_")
	tests := []struct {
		name, text string
		hit        bool
	}{
		{"a dotted id", "Refs: " + id, false},
		{"upper case", "Refs: QKV-41.7", false},
		{"in brackets", "(" + id + "), done", false},
		{"ending a sentence", "closes " + id + ".", false},
		{"possessive", id + "'s test", false},
		{"in a path", "docs/" + id + ".md", false},
		{"two ids", id + " and " + idPrefix + "-41.9", false},

		{"the token on its own", "built with " + idName, true},
		{"the token beside the id", id + " uses " + idName, true},
		{"no dot", "see " + idPrefix + "-41", true},
		{"a word, a hyphen and a number", idPrefix + "-41 is out", true},
		{"a prefix that is not in the set", otherPrefix + "-41.7.2", true},
		{"a longer listed token that runs into the id", "x-" + id, true},
		{"a longer token after", id + "-fix", true},
		{"joined by an underscore", id + "_fix", true},
		{"letters glued to the number", id + "b", true},
		{"a space for the dot", idPrefix + "-41 7", true},

		{"a listed name beside an id", testName + " " + id, true},
		{"a listed name in brackets before an id", "(" + testName + ")" + id, true},
		{"a listed name joined to an id by a dot", testName + "." + id, true},
		{"a listed name after an id and a slash", id + "/" + testName, true},
		{"an underscored name joined to an id by dots", underscored + "." + id + ".md", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.hit, nameHit(tt.text), "%q", tt.text)
		})
	}
}

// The term check does not use the prefix set.
func TestJudge_TicketPrefixesDoNotChangeTheTermCheck(t *testing.T) {
	l := idLists()
	l.terms[digest(idName)] = true
	hits := judge([]version{{Field: "description", Rev: "as written", At: cutoff, Text: "Refs: " + idPrefix + "-41.7"}}, l, cutoff)
	require.Len(t, hits, 1)
	assert.Equal(t, "term", hits[0].Class)
}

func TestLoadTicketIDs(t *testing.T) {
	write := func(t *testing.T, body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "prefixes.txt")
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		return path
	}
	t.Run("comments and blank lines are skipped", func(t *testing.T) {
		ids, err := loadTicketIDs(write(t, "# note\n\n  QKV \n"))
		require.NoError(t, err)
		require.NotNil(t, ids)
		assert.True(t, ids.MatchString("qkv-1.2"))
		assert.False(t, ids.MatchString("wvz-1.2"))
	})
	t.Run("a missing file skips nothing", func(t *testing.T) {
		ids, err := loadTicketIDs(filepath.Join(t.TempDir(), "absent"))
		require.NoError(t, err)
		assert.Nil(t, ids)
	})
	t.Run("a file with no prefix skips nothing", func(t *testing.T) {
		ids, err := loadTicketIDs(write(t, "# nothing yet\n"))
		require.NoError(t, err)
		assert.Nil(t, ids)
	})
	t.Run("a path that cannot be read as a file is refused", func(t *testing.T) {
		_, err := loadTicketIDs(t.TempDir())
		require.Error(t, err)
	})
	for _, bad := range []string{"q", "toolongprefix", "qk-v", "qkv|.*", "qk7"} {
		t.Run("refused: "+bad, func(t *testing.T) {
			_, err := loadTicketIDs(write(t, "QKV\n"+bad+"\n"))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "line 2")
			assert.NotContains(t, err.Error(), bad+"\n")
		})
	}
	t.Run("the committed file", func(t *testing.T) {
		ids, err := loadTicketIDs(filepath.Join("..", "..", ticketPrefixesFile))
		require.NoError(t, err)
		require.NotNil(t, ids)
		assert.True(t, ids.MatchString("mgit-1.2"))
	})
}
