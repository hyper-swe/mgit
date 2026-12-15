package guestbase

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Entries are placed inside the directory they are unpacked into: none writes,
// deletes or links anything outside it. Every "outside" path
// here is a folder of the test's own temporary directory. Refs: HSWE-47.17

// sandboxDirs returns the directory to unpack into and, beside it, a folder
// holding one file that no entry may touch.
func sandboxDirs(t *testing.T) (dest, outside string) {
	t.Helper()
	top := t.TempDir()
	dest = filepath.Join(top, "base")
	outside = filepath.Join(top, "outside")
	require.NoError(t, os.MkdirAll(dest, 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(outside, "kept"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "note"), []byte("mine"), 0o600))
	return dest, outside
}

// assertUntouched checks that outside holds exactly what sandboxDirs put there.
func assertUntouched(t *testing.T, outside string) {
	t.Helper()
	entries, err := os.ReadDir(outside)
	require.NoError(t, err, "the outside folder is gone")
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{"kept", "note"}, names, "outside changed")
	kept, err := os.ReadDir(filepath.Join(outside, "kept"))
	require.NoError(t, err)
	assert.Empty(t, kept, "outside changed")
	assert.Equal(t, "mine", readFile(t, outside, "note"), "outside changed")
}

func header(t *testing.T, tw *tar.Writer, typ byte, name, link string) {
	t.Helper()
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Linkname: link, Typeflag: typ, Mode: 0o755}))
}

func pullLayers(t *testing.T, dest string, layers ...func(tw *tar.Writer)) error {
	t.Helper()
	built := make([]*bytes.Buffer, 0, len(layers))
	for _, write := range layers {
		built = append(built, tarLayer(t, write))
	}
	srv, ref := layeredImage(t, built...)
	defer srv.Close()
	_, err := Pull(context.Background(), ref, dest, PullOptions{PlainHTTP: true})
	return err
}

// A link whose target climbs above the base is refused; an absolute target
// starts at the top of the base, so the same image entry lands inside it.
func TestExtract_NothingIsReachedThroughALinkOutOfTheBase(t *testing.T) {
	tests := []struct {
		name  string
		entry func(t *testing.T, tw *tar.Writer)
	}{
		{"file", func(t *testing.T, tw *tar.Writer) { file(t, tw, "x/placed", "layer", 0o644) }},
		{"file_over", func(t *testing.T, tw *tar.Writer) { file(t, tw, "x/note", "layer", 0o644) }},
		{"directory", func(t *testing.T, tw *tar.Writer) { header(t, tw, tar.TypeDir, "x/placed/", "") }},
		{"symlink", func(t *testing.T, tw *tar.Writer) { header(t, tw, tar.TypeSymlink, "x/placed", "/bin/sh") }},
		{"whiteout", func(t *testing.T, tw *tar.Writer) { file(t, tw, "x/.wh.note", "", 0o644) }},
		{"opaque_whiteout", func(t *testing.T, tw *tar.Writer) { file(t, tw, "x/.wh..wh..opq", "", 0o644) }},
		{"hard_link_from_outside", func(t *testing.T, tw *tar.Writer) { header(t, tw, tar.TypeLink, "copied", "x/note") }},
		{"hard_link_placed_outside", func(t *testing.T, tw *tar.Writer) {
			file(t, tw, "own", "layer", 0o644)
			header(t, tw, tar.TypeLink, "x/placed", "own")
		}},
	}
	targets := []struct {
		name  string
		link  func(outside string) string
		above bool
	}{
		{"absolute", func(outside string) string { return outside }, false},
		{"dotdot", func(string) string { return "../outside" }, true},
	}
	for _, target := range targets {
		for _, tt := range tests {
			t.Run(target.name+"/"+tt.name, func(t *testing.T) {
				dest, outside := sandboxDirs(t)

				err := pullLayers(t, dest,
					func(tw *tar.Writer) { header(t, tw, tar.TypeSymlink, "x", target.link(outside)) },
					func(tw *tar.Writer) { tt.entry(t, tw) })

				if target.above {
					assert.Error(t, err)
				}
				assertUntouched(t, outside)
				assert.NoFileExists(t, filepath.Join(dest, "copied"), "took a file from outside")
			})
		}
	}
}

// maxChain is how many links one path may pass through.
const maxChain = 40

// inner is an absolute link target that names nothing on the host, so no
// version of the unpacker can write there.
const inner = "/hswe4717-inner"

// Images keep links such as var/run -> /run, and later layers write under
// them.
func TestExtract_AnAbsoluteLinkStartsAtTheTopOfTheBase(t *testing.T) {
	lower := func(tw *tar.Writer) {
		file(t, tw, "hswe4717-inner/old", "old", 0o644)
		header(t, tw, tar.TypeDir, "var/", "")
		header(t, tw, tar.TypeSymlink, "var/run", inner)
	}
	at := func(dest, name string) string { return filepath.Join(dest, "hswe4717-inner", name) }

	t.Run("file", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		require.NoError(t, pullLayers(t, dest, lower,
			func(tw *tar.Writer) { file(t, tw, "var/run/new", "new", 0o644) }))
		assert.Equal(t, "new", readFile(t, dest, "hswe4717-inner/new"))
	})
	t.Run("folder", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		require.NoError(t, pullLayers(t, dest, lower,
			func(tw *tar.Writer) { header(t, tw, tar.TypeDir, "var/run/sub/", "") }))
		assert.DirExists(t, at(dest, "sub"))
	})
	t.Run("whiteout", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		require.NoError(t, pullLayers(t, dest, lower,
			func(tw *tar.Writer) { file(t, tw, "var/run/.wh.old", "", 0o644) }))
		assert.NoFileExists(t, at(dest, "old"), "still there")
	})
	t.Run("opaque_whiteout", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		require.NoError(t, pullLayers(t, dest, lower,
			func(tw *tar.Writer) { file(t, tw, "var/run/.wh..wh..opq", "", 0o644) }))
		assert.NoFileExists(t, at(dest, "old"), "still there")
	})
	t.Run("hard_link", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		require.NoError(t, pullLayers(t, dest, lower,
			func(tw *tar.Writer) { header(t, tw, tar.TypeLink, "copy", "var/run/old") }))
		assert.Equal(t, "old", readFile(t, dest, "copy"))
	})
	t.Run("chain_of_absolute_and_dotdot", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		require.NoError(t, pullLayers(t, dest, lower,
			func(tw *tar.Writer) {
				header(t, tw, tar.TypeSymlink, "hswe4717-inner/up", "../var/back")
				header(t, tw, tar.TypeSymlink, "var/back", "/opt")
			},
			func(tw *tar.Writer) { file(t, tw, "var/run/up/end", "end", 0o644) }))
		assert.Equal(t, "end", readFile(t, dest, "opt/end"))
	})
	t.Run("long_mixed_chain", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		require.NoError(t, pullLayers(t, dest, lower,
			func(tw *tar.Writer) {
				// Every even hop is absolute and every odd hop climbs and
				// comes back down.
				header(t, tw, tar.TypeSymlink, "h0", "/hswe4717-c/h1")
				for i := 1; i < 11; i += 2 {
					header(t, tw, tar.TypeSymlink, fmt.Sprintf("hswe4717-c/h%d", i), fmt.Sprintf("../hswe4717-d/h%d", i+1))
					next := fmt.Sprintf("/hswe4717-c/h%d", i+2)
					if i == 9 {
						next = "/hswe4717-end"
					}
					header(t, tw, tar.TypeSymlink, fmt.Sprintf("hswe4717-d/h%d", i+1), next)
				}
			},
			func(tw *tar.Writer) { file(t, tw, "h0/file", "far", 0o644) }))
		assert.Equal(t, "far", readFile(t, dest, "hswe4717-end/file"))
	})
}

// linkChain writes n links, a -> l1 -> ... -> end, none of them a loop.
func linkChain(t *testing.T, tw *tar.Writer, n int) {
	t.Helper()
	header(t, tw, tar.TypeDir, "end/", "")
	name := "a"
	for i := 1; i <= n; i++ {
		next := fmt.Sprintf("l%d", i)
		if i == n {
			next = "end"
		}
		header(t, tw, tar.TypeSymlink, name, next)
		name = next
	}
}

func TestExtract_AChainOfLinksIsFollowedUpToTheLimit(t *testing.T) {
	write := func(tw *tar.Writer) { file(t, tw, "a/placed", "layer", 0o644) }

	t.Run("at_the_limit", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		require.NoError(t, pullLayers(t, dest, func(tw *tar.Writer) { linkChain(t, tw, maxChain) }, write))
		assert.Equal(t, "layer", readFile(t, dest, "end/placed"))
	})
	t.Run("one_over", func(t *testing.T) {
		dest, _ := sandboxDirs(t)
		err := pullLayers(t, dest, func(tw *tar.Writer) { linkChain(t, tw, maxChain+1) }, write)
		assert.Error(t, err)
		assert.NoFileExists(t, filepath.Join(dest, "end", "placed"))
	})
}

func TestExtract_LinksThatNeverEndOrClimbOutAreRefused(t *testing.T) {
	links := map[string][][2]string{
		"loop":                        {{"a", "b"}, {"b", "a"}},
		"absolute_loop":               {{"a", "/b"}, {"b", "/a"}},
		"links_to_itself":             {{"a", "a"}},
		"absolute_then_above_the_top": {{"a", inner}, {"hswe4717-inner", "../outside"}},
	}
	for name, chain := range links {
		t.Run(name, func(t *testing.T) {
			dest, outside := sandboxDirs(t)

			err := pullLayers(t, dest,
				func(tw *tar.Writer) {
					for _, l := range chain {
						header(t, tw, tar.TypeSymlink, l[0], l[1])
					}
				},
				func(tw *tar.Writer) { file(t, tw, "a/placed", "layer", 0o644) })

			assert.Error(t, err)
			assertUntouched(t, outside)
		})
	}
}

func TestExtract_AnEntryCannotReplaceOrEmptyTheBaseItself(t *testing.T) {
	tests := []struct {
		name  string
		entry func(t *testing.T, tw *tar.Writer, outside string)
	}{
		{"root_becomes_a_link", func(t *testing.T, tw *tar.Writer, outside string) {
			header(t, tw, tar.TypeSymlink, "./", outside)
			file(t, tw, "placed", "layer", 0o644)
		}},
		{"root_becomes_a_file", func(t *testing.T, tw *tar.Writer, _ string) { file(t, tw, ".", "layer", 0o644) }},
		{"whiteout_of_the_folder_itself", func(t *testing.T, tw *tar.Writer, _ string) { file(t, tw, "a/.wh..", "", 0o644) }},
		{"whiteout_of_the_folder_above", func(t *testing.T, tw *tar.Writer, _ string) { file(t, tw, "a/.wh...", "", 0o644) }},
		{"whiteout_of_nothing", func(t *testing.T, tw *tar.Writer, _ string) { file(t, tw, "a/.wh.", "", 0o644) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dest, outside := sandboxDirs(t)

			err := pullLayers(t, dest,
				func(tw *tar.Writer) { file(t, tw, "a/own", "kept", 0o644) },
				func(tw *tar.Writer) { tt.entry(t, tw, outside) })

			assert.Error(t, err)
			assertUntouched(t, outside)
			info, statErr := os.Lstat(dest)
			require.NoError(t, statErr, "the base is gone")
			assert.True(t, info.IsDir(), "the base is no longer a folder")
			assert.Equal(t, "kept", readFile(t, dest, "a/own"))
		})
	}
}

// Merged-/usr images keep bin as a link to usr/bin; an entry under it belongs
// in usr/bin.
func TestExtract_ALinkThatStaysInsideTheBaseIsFollowed(t *testing.T) {
	dest, _ := sandboxDirs(t)

	require.NoError(t, pullLayers(t, dest,
		func(tw *tar.Writer) {
			header(t, tw, tar.TypeDir, "./", "")
			header(t, tw, tar.TypeDir, "usr/bin/", "")
			header(t, tw, tar.TypeSymlink, "bin", "usr/bin")
		},
		func(tw *tar.Writer) {
			header(t, tw, tar.TypeDir, "bin/", "")
			file(t, tw, "bin/tool", "ELF", 0o755)
		}))

	assert.Equal(t, "ELF", readFile(t, dest, "usr/bin/tool"))
	target, err := os.Readlink(filepath.Join(dest, "bin"))
	require.NoError(t, err)
	assert.Equal(t, "usr/bin", target)
}

func TestWritesAfterUnpacking_DoNotLeaveTheBase(t *testing.T) {
	writers := map[string]struct {
		file  string
		write func(dest string) error
	}{
		"declared_env": {declaredEnvFile, func(dest string) error { return writeDeclaredEnv(dest, "/bin") }},
		"composed_by":  {composedByFile, func(dest string) error { return WriteComposedBy(dest, "1.0.0", "") }},
	}
	for name, w := range writers {
		top := filepath.ToSlash(w.file)
		for filepath.Dir(top) != "." {
			top = filepath.Dir(top)
		}
		t.Run(name+"/through_an_absolute_link", func(t *testing.T) {
			dest, outside := sandboxDirs(t)
			require.NoError(t, os.Symlink(filepath.Join(outside, "kept"), filepath.Join(dest, top)))

			require.NoError(t, w.write(dest))

			assertUntouched(t, outside)
		})
		t.Run(name+"/through_a_link_above_the_top", func(t *testing.T) {
			dest, outside := sandboxDirs(t)
			require.NoError(t, os.Symlink("../outside/kept", filepath.Join(dest, top)))

			assert.Error(t, w.write(dest))
			assertUntouched(t, outside)
		})
		t.Run(name+"/over_a_link", func(t *testing.T) {
			dest, outside := sandboxDirs(t)
			full := filepath.Join(dest, filepath.FromSlash(w.file))
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
			require.NoError(t, os.Symlink(filepath.Join(outside, "note"), full))

			require.NoError(t, w.write(dest))

			assertUntouched(t, outside)
			info, err := os.Lstat(full)
			require.NoError(t, err)
			assert.True(t, info.Mode().IsRegular(), "the link is replaced by the file")
		})
	}
}

func TestMakeDir_ANestedNameUnderALinkAboveTheTopIsRefused(t *testing.T) {
	for _, target := range []string{"../outside", "../../outside"} {
		t.Run(target, func(t *testing.T) {
			dest, outside := sandboxDirs(t)
			require.NoError(t, os.Symlink(target, filepath.Join(dest, "x")))

			err := MakeDir(dest, "x/sub", 0o755)

			require.Error(t, err)
			assertUntouched(t, outside)
		})
	}
}
