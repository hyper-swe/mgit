package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What is written into a base after unpacking follows the image's own links,
// so it must not leave the base either. Every "outside" path is a folder of
// the test's own temporary directory. Refs: HSWE-47.17

func baseBesideOutside(t *testing.T) (base, outside string) {
	t.Helper()
	top := t.TempDir()
	base = filepath.Join(top, "base")
	outside = filepath.Join(top, "outside")
	require.NoError(t, os.MkdirAll(base, 0o750))
	require.NoError(t, os.MkdirAll(outside, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "kept"), []byte("mine"), 0o600))
	return base, outside
}

func assertOutsideUnchanged(t *testing.T, outside string) {
	t.Helper()
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	require.Len(t, entries, 1, "outside changed")
	got, err := os.ReadFile(filepath.Join(outside, "kept")) //nolint:gosec // test temp path
	require.NoError(t, err)
	assert.Equal(t, "mine", string(got), "outside changed")
}

func TestInjectGuestBinaries_ALinkedFolderNeverLeadsOutOfTheBase(t *testing.T) {
	for _, dir := range []string{"bin", "sbin"} {
		t.Run(dir+"/absolute", func(t *testing.T) {
			base, outside := baseBesideOutside(t)
			require.NoError(t, os.Symlink(outside, filepath.Join(base, dir)))

			require.NoError(t, injectGuestBinaries(base, fakeGuestBins(t), ""))

			assertOutsideUnchanged(t, outside)
		})
		t.Run(dir+"/above_the_top", func(t *testing.T) {
			base, outside := baseBesideOutside(t)
			require.NoError(t, os.Symlink("../outside", filepath.Join(base, dir)))

			err := injectGuestBinaries(base, fakeGuestBins(t), "")

			assert.Error(t, err)
			assertOutsideUnchanged(t, outside)
		})
	}
}

func TestInjectGuestBinaries_ALinkWhereABinaryGoesIsReplaced(t *testing.T) {
	base, outside := baseBesideOutside(t)
	require.NoError(t, os.MkdirAll(filepath.Join(base, "sbin"), 0o750))
	require.NoError(t, os.Symlink(filepath.Join(outside, "kept"), filepath.Join(base, "sbin", "mgit-guest")))

	require.NoError(t, injectGuestBinaries(base, fakeGuestBins(t), ""))

	assertOutsideUnchanged(t, outside)
	info, err := os.Lstat(filepath.Join(base, "sbin", "mgit-guest"))
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	assert.NotZero(t, info.Mode()&0o100, "the supervisor must be executable")
}

func TestInjectGuestBinaries_ASourceBuildNeverWritesThroughALink(t *testing.T) {
	base, outside := baseBesideOutside(t)
	require.NoError(t, os.MkdirAll(filepath.Join(base, "bin"), 0o750))
	require.NoError(t, os.Symlink(filepath.Join(outside, "kept"), filepath.Join(base, "bin", "mgit")))
	src := resolveGuestBinaries("", filepath.Join(t.TempDir(), "mgit"))

	err := injectGuestBinariesWith(base, src, func(_, out string) error {
		return os.WriteFile(out, []byte("built"), 0o600)
	})

	require.NoError(t, err)
	assertOutsideUnchanged(t, outside)
	got, err := os.ReadFile(filepath.Join(base, "bin", "mgit")) //nolint:gosec // test temp path
	require.NoError(t, err)
	assert.Equal(t, "built", string(got))
}

func TestInjectGuestBinaries_MergedUsrBaseStillTakesThePair(t *testing.T) {
	base, _ := baseBesideOutside(t)
	for _, d := range []string{"bin", "sbin"} {
		require.NoError(t, os.MkdirAll(filepath.Join(base, "usr", d), 0o750))
		require.NoError(t, os.Symlink("usr/"+d, filepath.Join(base, d)))
	}

	require.NoError(t, injectGuestBinaries(base, fakeGuestBins(t), ""))

	assert.FileExists(t, filepath.Join(base, "usr", "sbin", "mgit-guest"))
	assert.FileExists(t, filepath.Join(base, "usr", "bin", "mgit"))
}

func TestEnsureGuestMountDirs_StaysInsideTheBase(t *testing.T) {
	base, outside := baseBesideOutside(t)
	require.NoError(t, os.Symlink(outside, filepath.Join(base, "proc")))

	require.NoError(t, ensureGuestMountDirs(base))

	assertOutsideUnchanged(t, outside)
	for _, dir := range guestBaseMountDirs {
		info, err := os.Lstat(filepath.Join(base, dir))
		require.NoError(t, err, dir)
		if dir != "proc" {
			assert.True(t, info.IsDir(), dir)
		}
	}
}
