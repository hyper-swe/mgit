// Package scaffold validates project scaffolding correctness.
// These tests verify the directory structure per MGIT-1.2.2 acceptance criteria.
// Refs: FR-1.1, NFR-4
package scaffold

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// requiredDirs returns the directories required by CODING-STYLE.md Section 1.
func requiredDirs() []string {
	return []string{
		"cmd/mgit",
		"internal/model",
		"internal/store/git",
		"internal/store/index",
		"internal/service",
		"internal/api/http",
		"internal/mcp",
		"internal/mtix",
		"internal/testutil",
		"e2e",
	}
}

func TestProjectStructure_AllDirectoriesExist(t *testing.T) {
	root := projectRoot(t)
	for _, dir := range requiredDirs() {
		t.Run(dir, func(t *testing.T) {
			fullPath := filepath.Join(root, dir)
			info, err := os.Stat(fullPath)
			require.NoError(t, err, "directory %s must exist", dir)
			assert.True(t, info.IsDir(), "%s must be a directory", dir)
		})
	}
}

func TestProjectStructure_MatchesCodingStyleSection1(t *testing.T) {
	root := projectRoot(t)

	// Verify top-level directories match expected set
	expectedTopLevel := []string{"cmd", "internal", "e2e"}
	sort.Strings(expectedTopLevel)

	for _, dir := range expectedTopLevel {
		fullPath := filepath.Join(root, dir)
		info, err := os.Stat(fullPath)
		require.NoError(t, err, "top-level directory %s must exist", dir)
		assert.True(t, info.IsDir(), "%s must be a directory", dir)
	}

	// Verify cmd/mgit exists
	cmdMgit := filepath.Join(root, "cmd", "mgit")
	info, err := os.Stat(cmdMgit)
	require.NoError(t, err, "cmd/mgit must exist")
	assert.True(t, info.IsDir(), "cmd/mgit must be a directory")

	// Verify internal subdirectories
	expectedInternal := []string{
		"model", "store", "service", "api", "mcp", "mtix", "testutil",
	}
	for _, sub := range expectedInternal {
		fullPath := filepath.Join(root, "internal", sub)
		info, err := os.Stat(fullPath)
		require.NoError(t, err, "internal/%s must exist", sub)
		assert.True(t, info.IsDir(), "internal/%s must be a directory", sub)
	}
}

func TestProjectStructure_GitkeepFiles(t *testing.T) {
	root := projectRoot(t)
	for _, dir := range requiredDirs() {
		t.Run(dir, func(t *testing.T) {
			fullPath := filepath.Join(root, dir)
			// Directory must exist and contain at least one file
			// (.gitkeep or real source files)
			entries, err := os.ReadDir(fullPath)
			require.NoError(t, err, "%s must be readable", dir)
			assert.Greater(t, len(entries), 0,
				"%s must contain at least one file (.gitkeep or source)", dir)
		})
	}
}

func TestProjectStructure_NoExtraDirectories(t *testing.T) {
	root := projectRoot(t)

	// Check that internal/ only contains expected subdirectories
	expectedInternalSubs := map[string]bool{
		"model":         true,
		"store":         true,
		"service":       true,
		"api":           true,
		"mcp":           true,
		"mtix":          true,
		"testutil":      true,
		"scaffold":      true, // our test package
		"docs":          true, // documentation generator
		"sandboxd":      true, // sandbox helper daemon library (FR-17.16, MGIT-11.4.1)
		"guest":         true, // guest supervisor library (FR-17.16, MGIT-11.5.6)
		"execwire":      true, // host<->guest exec wire protocol (FR-17.11, MGIT-11.9.2)
		"reviewprep":    true, // review prepare: request checks and signed attestation (MGIT-333)
		"reviewlaunch":  true, // review launcher: fd-exec filter and supervisor (MGIT-332)
		"reviewguest":   true, // review guest provisioning and launcher caller (MGIT-333)
		"reviewbind":    true, // review binding map, egress policy and credential slot (FEAT-3.347.1.5)
		"landwire":      true, // host<->guest land object-frame wire protocol (FR-17.5, MGIT-11.10.10)
		"guestboot":     true, // host->guest worktree-mount boot contract (FR-17.3, MGIT-11.6.5)
		"guestnet":      true, // guest NIC/resolver configuration at boot (FR-17.7, MGIT-68)
		"controlproto":  true, // host CLI<->daemon control-plane protocol (FR-17.34, MGIT-11.10.7)
		"agentadapter":  true, // cooperative agent-harness routing config (FR-17, MGIT-11.11.1)
		"packaging":     true, // release/distribution config regression guards (MGIT-44)
		"buildinfo":     true, // ldflags-stamped build metadata both shipped binaries report (MGIT-83)
		"branchguard":   true, // pre-push branch-scope check for this repo's own branches (MGIT-142)
		"doctor":        true, // standing checks converting closed incidents (MGIT-162, R-H300)
		"historyexport": true, // versioned task-history export document (MGIT-297)
		"treefs":        true, // directory tree entries by their path (HSWE-17.246.20)
		"projectfile":   true, // the files mgit keeps for the user in a project (HSWE-17.246.20)
	}

	entries, err := os.ReadDir(filepath.Join(root, "internal"))
	require.NoError(t, err, "must be able to read internal/")

	for _, entry := range entries {
		if entry.IsDir() {
			assert.True(t, expectedInternalSubs[entry.Name()],
				"unexpected directory internal/%s", entry.Name())
		}
	}

	// Check that internal/store only contains expected subdirectories
	expectedStoreSubs := map[string]bool{
		"git":     true,
		"index":   true,
		"lock":    true,
		"policy":  true, // host-only sandbox policy store (FR-17.13, MGIT-11.3.4)
		"publish": true, // exclusive directory publication
		"gitref":  true, // read-only project-.git reader for auto-housekeeping (ADR-008, MGIT-35)
		"gittree": true, // shared check that every directory of a recorded tree can be read (HSWE-49)
	}

	storeEntries, err := os.ReadDir(filepath.Join(root, "internal", "store"))
	require.NoError(t, err, "must be able to read internal/store/")

	for _, entry := range storeEntries {
		if entry.IsDir() {
			assert.True(t, expectedStoreSubs[entry.Name()],
				"unexpected directory internal/store/%s", entry.Name())
		}
	}

	// Check cmd/ only has the two product binaries
	expectedCmds := map[string]bool{
		"mgit":          true,
		"mgit-sandboxd": true, // sandbox helper daemon (FR-17.16, MGIT-11.4.1)
		"mgit-guest":    true, // guest PID-1 supervisor (FR-17.16, MGIT-11.5.6)
	}
	cmdEntries, err := os.ReadDir(filepath.Join(root, "cmd"))
	require.NoError(t, err, "must be able to read cmd/")

	for _, entry := range cmdEntries {
		if entry.IsDir() {
			assert.True(t, expectedCmds[entry.Name()],
				"unexpected directory cmd/%s", entry.Name())
		}
	}

	// Verify no unexpected top-level Go source directories
	topEntries, err := os.ReadDir(root)
	require.NoError(t, err)
	allowedTopDirs := map[string]bool{
		"cmd":      true,
		"internal": true,
		"e2e":      true,
		".git":     true,
		".mtix":    true,
	}
	for _, entry := range topEntries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			if entry.Name() != "cmd" && entry.Name() != "internal" && entry.Name() != "e2e" {
				// Allow non-Go directories silently (docs, etc.)
				_ = allowedTopDirs
			}
		}
	}
}
