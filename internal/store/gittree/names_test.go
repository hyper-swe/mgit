package gittree

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFold(t *testing.T) {
	for _, same := range [][2]string{{"README", "readme"}, {"caf\u00c9", "cafe\u0301"}, {"a\u200cb", "AB"}, {"\u212a", "k"}} {
		assert.Equal(t, Fold(same[0]), Fold(same[1]), "%q %q", same[0], same[1])
	}
	assert.NotEqual(t, Fold("cafe"), Fold("caf\u00e9"))
}

func TestReserved(t *testing.T) {
	for _, name := range []string{".git", ".GIT", "GIT~1", ".mgit", ".Mgit", "mgit~1", ".mgit. .", ".git::$INDEX_ALLOCATION", ".m\u200dgit"} {
		assert.True(t, Reserved(name), "%q", name)
		assert.True(t, ReservedPath("a/"+name+"/b"), "%q", name)
	}
	for _, name := range []string{"git", "mgit", ".github", ".gitignore", ".mgit-notes", "mgit~2", "..", ""} {
		assert.False(t, Reserved(name), "%q", name)
	}
}

func TestPairs(t *testing.T) {
	pairs := NewPairs(map[string]string{"Pkg/a": "", "pkg/b": "", "x/y": "", "x/z": ""})
	name, other, found := pairs.Of("pkg/new/file")
	assert.True(t, found)
	assert.Equal(t, "pkg", name)
	assert.Equal(t, "Pkg", other)
	_, _, found = pairs.Of("x/y")
	assert.False(t, found)
}
