package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hyper-swe/mgit/internal/agentadapter"
)

// staleSandboxBlocks returns the files in this repository and its task
// worktrees that hold a generated sandbox block while no sandbox is bound
// there. The daemon is asked only when some file holds a block.
// Refs: HSWE-47.8.1
func staleSandboxBlocks(ctx context.Context, app *App, connect connectFunc) ([]string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	root, err := sandboxRepoRoot(cwd)
	if err != nil {
		return nil, err
	}
	worktrees, err := app.Index.ListWorktrees(ctx)
	if err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}
	paths := []string{root}
	for _, wt := range worktrees {
		paths = append(paths, wt.Path)
	}

	holding := map[string][]string{}
	for _, path := range paths {
		files, err := agentadapter.SandboxBlockFiles(path)
		if err != nil {
			return nil, err
		}
		if len(files) > 0 {
			holding[samePath(path)] = files
		}
	}
	if len(holding) == 0 {
		return nil, nil
	}

	cl, err := connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("no sandbox daemon reachable: %w", err)
	}
	bound, err := cl.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list sandboxes: %w", err)
	}
	for _, sb := range bound {
		delete(holding, samePath(sb.WorktreePath))
	}

	var stale []string
	for _, path := range paths {
		key := samePath(path)
		stale = append(stale, holding[key]...)
		delete(holding, key)
	}
	return stale, nil
}

// samePath is path with its symlinks resolved, so two spellings of one
// directory compare equal. A path that cannot be resolved is only cleaned.
func samePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}
