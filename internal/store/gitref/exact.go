package gitref

import (
	"encoding/hex"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// FrozenSnapshot holds the source identities and raw bytes of a local commit.
type FrozenSnapshot struct {
	Commit, Tree string
	Files        []CommittedFile
}

// ExactSnapshot reads a full local Git commit ID without resolving HEAD,
// expanding a revision expression, or applying checkout transformations.
func ExactSnapshot(root, oid string) (FrozenSnapshot, error) {
	if len(oid) != 40 {
		return FrozenSnapshot{}, fmt.Errorf("expected full 40-hex commit ID")
	}
	if _, err := hex.DecodeString(oid); err != nil {
		return FrozenSnapshot{}, fmt.Errorf("invalid commit ID: %w", err)
	}
	dir, err := resolveGitDir(root)
	if err != nil {
		return FrozenSnapshot{}, err
	}
	oid = strings.ToLower(oid)
	tree, err := headTree(dir, oid)
	if err != nil {
		return FrozenSnapshot{}, err
	}
	result := FrozenSnapshot{Commit: oid, Tree: tree.Hash.String()}
	if err := readExactTree(tree, "", &result.Files); err != nil {
		return FrozenSnapshot{}, err
	}
	return result, nil
}

func readExactTree(tree *object.Tree, parent string, files *[]CommittedFile) error {
	seen := make(map[string]bool)
	for _, entry := range tree.Entries {
		name := entry.Name
		key := norm.NFC.String(cases.Fold().String(norm.NFC.String(name)))
		if !portableComponent(name) || seen[key] {
			return fmt.Errorf("unrepresentable or colliding tree entry %q in %q", name, parent)
		}
		seen[key] = true
		rel := path.Join(parent, name)
		switch entry.Mode {
		case filemode.Dir:
			child, err := tree.Tree(name)
			if err != nil {
				return fmt.Errorf("read directory %q: %w", rel, err)
			}
			if len(child.Entries) == 0 {
				return fmt.Errorf("empty tree %q cannot be represented", rel)
			}
			if err := readExactTree(child, rel, files); err != nil {
				return err
			}
		case filemode.Regular, filemode.Executable, filemode.Symlink:
			f, err := tree.File(name)
			if err != nil {
				return fmt.Errorf("read file %q: %w", rel, err)
			}
			content, err := f.Contents()
			if err != nil {
				return fmt.Errorf("read blob %q: %w", rel, err)
			}
			*files = append(*files, CommittedFile{Path: rel, Mode: entry.Mode, Content: []byte(content)})
		default:
			return fmt.Errorf("unsupported mode %s at %q", entry.Mode, rel)
		}
	}
	return nil
}

func portableComponent(name string) bool {
	if name == "" || !utf8.ValidString(name) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.ContainsAny(name, "/\\:*\"<>?|") || strings.EqualFold(name, ".git") || strings.EqualFold(name, ".mgit") {
		return false
	}
	for _, r := range name {
		if r < 32 {
			return false
		}
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if suffix, ok := strings.CutPrefix(stem, prefix); ok && suffix != "" && strings.Contains("123456789¹²³", suffix) && utf8.RuneCountInString(suffix) == 1 {
			return false
		}
	}
	return true
}
