package gittree

import (
	"path"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// ignored are the characters some macOS disks leave out when they compare
// names; git's own path protection uses the same list.
var ignored = strings.NewReplacer(
	"\u200c", "", "\u200d", "", "\u200e", "", "\u200f", "",
	"\u202a", "", "\u202b", "", "\u202c", "", "\u202d", "", "\u202e", "",
	"\u206a", "", "\u206b", "", "\u206c", "", "\u206d", "", "\u206e", "", "\u206f", "",
	"\ufeff", "")

// Fold returns a form of a name or path that is equal for all spellings some
// disk takes for one: other letter case, other Unicode form, ignored characters.
func Fold(name string) string {
	ascii := true
	for i := 0; i < len(name) && ascii; i++ {
		ascii = name[i] < 0x80
	}
	if ascii {
		return strings.ToLower(name) // the same answer, for nearly every name
	}
	return norm.NFD.String(cases.Fold().String(norm.NFD.String(ignored.Replace(name))))
}

// Reserved reports whether some disk takes this path component for .git or
// .mgit. Beyond Fold these are the Windows forms: the short name, trailing dots
// and spaces, and a stream suffix. It gives one answer on every system, since a
// tree made on one is used on another.
//
// The tree walker of go-git refuses the forms of .git itself. That check is not
// exported and does not know .mgit.
func Reserved(component string) bool {
	name, _, _ := strings.Cut(Fold(component), ":")
	switch strings.TrimRight(name, " .") {
	case ".git", "git~1", ".mgit", "mgit~1":
		return true
	}
	return false
}

// ReservedPath reports whether any component of a slash-separated path is
// Reserved.
func ReservedPath(p string) bool {
	for _, component := range strings.Split(p, "/") {
		if Reserved(component) {
			return true
		}
	}
	return false
}

// Pairs finds names in a set of file paths, folders included, that differ only
// in a way Fold levels out.
type Pairs map[string]map[string]bool

// NewPairs reads the paths of a tree's files.
func NewPairs(files map[string]string) Pairs {
	pairs := Pairs{}
	for file := range files {
		for p := file; p != "."; p = path.Dir(p) {
			key := Fold(p)
			if pairs[key][p] {
				break // its folders are known, too
			}
			if pairs[key] == nil {
				pairs[key] = map[string]bool{}
			}
			pairs[key][p] = true
		}
	}
	return pairs
}

// Of returns two names that differ only that way, when p or a folder of p is
// one of them.
func (pairs Pairs) Of(p string) (name, other string, found bool) {
	for ; p != "."; p = path.Dir(p) {
		for spelled := range pairs[Fold(p)] {
			if spelled != p && (other == "" || spelled < other) {
				other = spelled
			}
		}
		if other != "" {
			return p, other, true
		}
	}
	return "", "", false
}
