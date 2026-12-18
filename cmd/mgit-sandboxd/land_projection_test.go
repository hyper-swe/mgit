package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/service"
	gitstore "github.com/hyper-swe/mgit/internal/store/git"
	"github.com/hyper-swe/mgit/internal/store/index"
	"github.com/stretchr/testify/require"
)

type projectionResolver struct{ path string }

func (r projectionResolver) Status(context.Context, string) (*model.SandboxInfo, error) {
	return &model.SandboxInfo{ID: "sandbox", TaskID: "MGIT-317", WorktreePath: r.path}, nil
}

type projectionFixture struct {
	p                       *landProjection
	root, native, tip, base string
	idx                     *index.Store
	repo                    *gitstore.Repository
}

func newProjectionFixture(t *testing.T) projectionFixture {
	return newProjectionFixtureMode(t, "regular")
}

func newProjectionFixtureMode(t *testing.T, mode string) projectionFixture {
	t.Helper()
	ctx := context.Background()
	clock := func() time.Time { return time.Unix(1, 0) }
	root, native, guest := t.TempDir(), t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "existing.txt"), []byte("base\n"), 0600))
	switch mode {
	case "executable":
		require.NoError(t, os.Chmod(filepath.Join(root, "existing.txt"), 0700)) //nolint:gosec // G302: exercise the executable mode required by projection
	case "symlink":
		require.NoError(t, os.Remove(filepath.Join(root, "existing.txt")))
		require.NoError(t, os.Symlink("base-link", filepath.Join(root, "existing.txt")))
	}
	if mode == "generated" {
		require.NoError(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(landingDoc("base")), 0600))
	}
	repo, err := gitstore.Init(root, clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	base, err := repo.Head()
	require.NoError(t, err)
	bs := gitstore.NewBranchStore(repo)
	require.NoError(t, bs.CreateBranch(ctx, &model.Branch{Name: model.TaskBranchName("MGIT-317"), HeadCommit: base}))
	require.NoError(t, bs.CreateBranch(ctx, &model.Branch{Name: "guest", HeadCommit: base}))
	ws := gitstore.NewWorktreeStore(repo)
	require.NoError(t, ws.WriteWorktreeMarker(guest, "guest", "MGIT-317"))
	require.NoError(t, ws.WriteWorktreeMarker(native, model.TaskBranchName("MGIT-317"), "MGIT-317"))
	require.NoError(t, os.WriteFile(filepath.Join(native, "existing.txt"), []byte("base\n"), 0600))
	switch mode {
	case "executable":
		require.NoError(t, os.Chmod(filepath.Join(native, "existing.txt"), 0700)) //nolint:gosec // G302: exercise the executable mode required by projection
	case "symlink":
		require.NoError(t, os.Remove(filepath.Join(native, "existing.txt")))
		require.NoError(t, os.Symlink("base-link", filepath.Join(native, "existing.txt")))
	}
	gr, err := gitstore.OpenLinked(guest, repo.MgitDir(), "guest", clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = gr.Close() })
	require.NoError(t, os.WriteFile(filepath.Join(guest, "existing.txt"), []byte("guest\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(guest, "new.txt"), []byte("new\n"), 0600))
	gws := gitstore.NewWorktreeStore(gr)
	switch mode {
	case "generated":
		require.NoError(t, gitstore.RecordGeneratedPaths(native, []string{"AGENTS.md"}))
		require.NoError(t, os.WriteFile(filepath.Join(native, "AGENTS.md"), []byte(landingDoc("host")), 0600))
		require.NoError(t, os.WriteFile(filepath.Join(guest, "AGENTS.md"), []byte(landingDoc("commit")), 0600))
		require.NoError(t, gws.Add(ctx, "AGENTS.md"))
	case "deleted":
		require.NoError(t, os.Remove(filepath.Join(guest, "existing.txt")))
	}
	require.NoError(t, gws.Add(ctx, "existing.txt"))
	require.NoError(t, gws.Add(ctx, "new.txt"))
	tip, err := gitstore.NewCommitStore(gr).CreateCommit(ctx, &model.Commit{AgentID: "test", Message: "test: guest"})
	require.NoError(t, err)
	idx, err := index.New(filepath.Join(repo.MgitDir(), "index.db"), clock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	require.NoError(t, idx.InsertWorktree(ctx, &model.WorktreeInfo{Path: native, Branch: model.TaskBranchName("MGIT-317"), TaskID: "MGIT-317"}))
	p := &landProjection{repoRoot: root, resolver: projectionResolver{native}, idx: idx, clock: clock}
	return projectionFixture{p, root, native, tip, base, idx, repo}
}

func TestLandProjection_NativeDeliveryAndRetry(t *testing.T) {
	f := newProjectionFixture(t)
	ctx := context.Background()
	require.NoError(t, os.WriteFile(filepath.Join(f.native, "unrelated.txt"), []byte("host only\n"), 0600))
	require.NoError(t, f.p.FastForward(ctx, "MGIT-317", f.tip))
	for path, want := range map[string]string{"existing.txt": "guest\n", "new.txt": "new\n"} {
		b, err := readProjectionFile(f.native, path)
		require.NoError(t, err)
		require.Equal(t, want, string(b))
	}
	b, err := readProjectionFile(f.root, "existing.txt")
	require.NoError(t, err)
	require.Equal(t, "base\n", string(b))
	_, err = os.Stat(filepath.Join(f.root, "new.txt"))
	require.True(t, os.IsNotExist(err))
	require.NoError(t, f.p.FastForward(ctx, "MGIT-317", f.tip), "same tip is idempotent")
	require.ErrorContains(t, f.p.FastForward(ctx, "MGIT-317", f.base), "non-fast-forward")
}

func TestLandProjection_RefusesHostEditsAndCollisions(t *testing.T) {
	for _, kind := range []string{"modified", "deleted", "untracked collision", "marker task", "marker store", "marker branch", "missing marker", "registry mismatch"} {
		t.Run(kind, func(t *testing.T) {
			f := newProjectionFixture(t)
			switch kind {
			case "modified":
				require.NoError(t, os.WriteFile(filepath.Join(f.native, "existing.txt"), []byte("host edit\n"), 0600))
			case "deleted":
				require.NoError(t, os.Remove(filepath.Join(f.native, "existing.txt")))
			case "untracked collision":
				require.NoError(t, os.WriteFile(filepath.Join(f.native, "new.txt"), []byte("host untracked\n"), 0600))
			case "marker task", "marker store", "marker branch":
				m, _, err := gitstore.ReadWorktreeMarker(f.native)
				require.NoError(t, err)
				switch kind {
				case "marker task":
					m.Task = "MGIT-999"
				case "marker store":
					m.Store = t.TempDir()
				case "marker branch":
					m.Branch = "main"
				}
				// Write through the public marker API, preserving its schema.
				store := f.repo
				if kind == "marker store" {
					store, err = gitstore.Init(m.Store, time.Now)
					require.NoError(t, err)
					defer func() { _ = store.Close() }()
				}
				require.NoError(t, gitstore.NewWorktreeStore(store).WriteWorktreeMarker(f.native, m.Branch, m.Task))
			case "missing marker":
				require.NoError(t, os.Remove(filepath.Join(f.native, ".mgit", "worktree")))
			case "registry mismatch":
				f.p.resolver = projectionResolver{t.TempDir()}
			}
			require.Error(t, f.p.FastForward(context.Background(), "MGIT-317", f.tip))
			b, err := gitstore.NewBranchStore(f.repo).GetBranch(context.Background(), model.TaskBranchName("MGIT-317"))
			require.NoError(t, err)
			require.Equal(t, f.base, b.HeadCommit)
			if kind == "modified" {
				b, err := readProjectionFile(f.native, "existing.txt")
				require.NoError(t, err)
				require.Equal(t, "host edit\n", string(b))
			}
			if kind == "untracked collision" {
				b, err := readProjectionFile(f.native, "new.txt")
				require.NoError(t, err)
				require.Equal(t, "host untracked\n", string(b))
			}
		})
	}
}

type projectionSummaryStub struct{}

func (projectionSummaryStub) Land(context.Context, string) (*service.LandSummary, error) {
	return &service.LandSummary{Branch: model.TaskBranchName("MGIT-317")}, nil
}

func TestLandProjection_AlreadyImportedCannotSilentlySucceed(t *testing.T) {
	f := newProjectionFixture(t)
	ctx := context.Background()
	require.NoError(t, f.idx.AppendTaskCommits(ctx, []index.TaskCommitInsert{{TaskID: "MGIT-317", CommitHash: f.tip, ContentHash: "verified", AgentID: "test", Position: 0, SandboxID: "sandbox", Origin: index.OriginLand}}))
	adapter := landAdapter{svc: projectionSummaryStub{}, projection: f.p}
	_, _, err := adapter.Land(ctx, "MGIT-317")
	require.NoError(t, err, "zero-new land must retry pending projection safely")
	n, _, err := adapter.Land(ctx, "MGIT-317")
	require.NoError(t, err)
	require.Zero(t, n)
	require.NoError(t, os.Remove(filepath.Join(f.native, "new.txt")))
	_, _, err = adapter.Land(ctx, "MGIT-317")
	require.ErrorContains(t, err, "native projection would overwrite")
	_, err = os.Stat(filepath.Join(f.native, "new.txt"))
	require.True(t, os.IsNotExist(err), "check must not restore over host changes")
}

func TestLandProjection_NormalRootAndMissingBinding(t *testing.T) {
	f := newProjectionFixture(t)
	ctx := context.Background()
	// A normal-root sandbox has no linked registration, but still publishes on
	// its task's logical HEAD, never the shared main HEAD.
	require.NoError(t, f.idx.DeleteWorktree(ctx, f.native))
	f.p.resolver = projectionResolver{f.root}
	require.NoError(t, f.p.FastForward(ctx, "MGIT-317", f.tip))
	b, err := readProjectionFile(f.root, "new.txt")
	require.NoError(t, err)
	require.Equal(t, "new\n", string(b))
	head, err := f.repo.Head()
	require.NoError(t, err)
	require.Equal(t, f.base, head)
	f.p.resolver = projectionResolver{""}
	require.ErrorContains(t, f.p.FastForward(ctx, "MGIT-317", f.tip), "binding is missing")
}

func TestLandProjection_SyncedHostAlreadyMatchesTip(t *testing.T) {
	f := newProjectionFixture(t)
	for path, data := range map[string]string{"existing.txt": "guest\n", "new.txt": "new\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(f.native, path), []byte(data), 0600))
	}
	require.NoError(t, f.p.FastForward(context.Background(), "MGIT-317", f.tip))
}

func TestLandProjection_RetryAfterConflictCleanup(t *testing.T) {
	f := newProjectionFixture(t)
	ctx := context.Background()
	require.NoError(t, os.WriteFile(filepath.Join(f.native, "existing.txt"), []byte("unrelated host edit\n"), 0600))
	require.NoError(t, f.idx.AppendTaskCommits(ctx, []index.TaskCommitInsert{{TaskID: "MGIT-317", CommitHash: f.tip, ContentHash: "verified", AgentID: "test", Position: 0, SandboxID: "sandbox", Origin: index.OriginLand}}))
	adapter := landAdapter{svc: projectionSummaryStub{}, projection: f.p}
	_, _, err := adapter.Land(ctx, "MGIT-317")
	require.Error(t, err)
	data, err := readProjectionFile(f.native, "existing.txt")
	require.NoError(t, err)
	require.Equal(t, "unrelated host edit\n", string(data))
	require.NoError(t, os.WriteFile(filepath.Join(f.native, "existing.txt"), []byte("base\n"), 0600))
	_, _, err = adapter.Land(ctx, "MGIT-317")
	require.NoError(t, err, "cleaning host state must make the public land retry finish projection")
	data, err = readProjectionFile(f.native, "new.txt")
	require.NoError(t, err)
	require.Equal(t, "new\n", string(data))
}

func TestProjectionShellQuote(t *testing.T) {
	require.Equal(t, "'./file'\"'\"'$(literal)'", projectionShellQuote("./file'$(literal)"))
}

// Relative host registrations must not be interpreted relative to the daemon's
// process cwd, nor compared as relative strings with the absolute sandbox path.
func TestLandProjection_RelativeRegistration(t *testing.T) {
	for _, kind := range []string{"relative", "dot-relative", "symlink", "mismatch", "branch mismatch"} {
		t.Run(kind, func(t *testing.T) {
			if runtime.GOOS == "windows" && kind == "symlink" {
				t.Skip("requires host symlink creation privileges")
			}
			f := newProjectionFixture(t)
			ctx := context.Background()
			registered, err := filepath.Rel(f.root, f.native)
			require.NoError(t, err)
			switch kind {
			case "dot-relative":
				registered = "." + string(filepath.Separator) + registered
			case "symlink":
				link := filepath.Join(f.root, "native-link")
				require.NoError(t, os.Symlink(f.native, link))
				registered = "native-link"
			case "mismatch":
				registered = "."
			}
			branch := model.TaskBranchName("MGIT-317")
			if kind == "branch mismatch" {
				branch = "main"
			}
			require.NoError(t, f.idx.DeleteWorktree(ctx, f.native))
			require.NoError(t, f.idx.InsertWorktree(ctx, &model.WorktreeInfo{Path: registered, Branch: branch, TaskID: "MGIT-317"}))
			err = f.p.FastForward(ctx, "MGIT-317", f.tip)
			if kind == "mismatch" || kind == "branch mismatch" {
				require.ErrorContains(t, err, "registration does not match")
				b, getErr := gitstore.NewBranchStore(f.repo).GetBranch(ctx, model.TaskBranchName("MGIT-317"))
				require.NoError(t, getErr)
				require.Equal(t, f.base, b.HeadCommit)
				data, readErr := readProjectionFile(f.native, "existing.txt")
				require.NoError(t, readErr)
				require.Equal(t, "base\n", string(data))
				return
			}
			require.NoError(t, err)
			data, err := readProjectionFile(f.native, "new.txt")
			require.NoError(t, err)
			require.Equal(t, "new\n", string(data))
			data, err = readProjectionFile(f.root, "existing.txt")
			require.NoError(t, err)
			require.Equal(t, "base\n", string(data))
			require.NoError(t, f.p.Check(ctx, "MGIT-317"))
		})
	}
}

func TestLandProjection_DivergenceExplainsRetainedCommit(t *testing.T) {
	f := newProjectionFixture(t)
	ctx := context.Background()
	native, err := gitstore.OpenLinked(f.native, f.repo.MgitDir(), model.TaskBranchName("MGIT-317"), time.Now)
	require.NoError(t, err)
	defer func() { _ = native.Close() }()
	require.NoError(t, os.WriteFile(filepath.Join(f.native, "host-only.txt"), []byte("host commit\n"), 0600))
	require.NoError(t, gitstore.NewWorktreeStore(native).Add(ctx, "host-only.txt"))
	hostTip, err := gitstore.NewCommitStore(native).CreateCommit(ctx, &model.Commit{AgentID: "test", Message: "test: native history moved"})
	require.NoError(t, err)
	require.NoError(t, f.idx.AppendTaskCommits(ctx, []index.TaskCommitInsert{{TaskID: "MGIT-317", CommitHash: f.tip, ContentHash: "verified", AgentID: "test", Position: 0, SandboxID: "sandbox", Origin: index.OriginLand}}))
	err = f.p.FastForward(ctx, "MGIT-317", f.tip)
	require.ErrorContains(t, err, "non-fast-forward")
	require.ErrorContains(t, err, "host tip "+hostTip[:8])
	require.ErrorContains(t, err, "guest base "+f.base[:8])
	require.ErrorContains(t, err, "guest commit "+f.tip[:8]+" is retained in task ledger")
	require.ErrorContains(t, err, "no automatic recovery yet: MGIT-319")
	b, err := gitstore.NewBranchStore(f.repo).GetBranch(ctx, model.TaskBranchName("MGIT-317"))
	require.NoError(t, err)
	require.Equal(t, hostTip, b.HeadCommit)
	data, err := readProjectionFile(f.native, "host-only.txt")
	require.NoError(t, err)
	require.Equal(t, "host commit\n", string(data))
	_, err = os.Stat(filepath.Join(f.native, "new.txt"))
	require.True(t, os.IsNotExist(err))
}

func TestLandProjection_DivergenceDoesNotInventLedgerRetention(t *testing.T) {
	f := newProjectionFixture(t)
	ctx := context.Background()
	require.NoError(t, f.p.FastForward(ctx, "MGIT-317", f.tip))
	err := f.p.FastForward(ctx, "MGIT-317", f.base)
	require.ErrorContains(t, err, "non-fast-forward")
	require.ErrorContains(t, err, "no automatic recovery yet: MGIT-319")
	require.NotContains(t, err.Error(), "is retained in task ledger")
}

// A recovery command must use admitted native content, never the pending tip.
func TestLandProjection_RecoveryUsesAdmittedNativeCheckpoint(t *testing.T) {
	for _, mode := range []string{"regular", "executable", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			f := newProjectionFixtureMode(t, mode)
			ctx := context.Background()
			require.NoError(t, f.idx.AddCommitToTask(ctx, "MGIT-317", f.base, "host-base", "test", 0))
			require.NoError(t, f.idx.AppendTaskCommit(ctx, index.TaskCommitInsert{TaskID: "MGIT-317", CommitHash: f.tip, ContentHash: "verified", Position: 1, Origin: index.OriginLand}))
			require.NoError(t, os.Remove(filepath.Join(f.native, "existing.txt")))
			require.NoError(t, os.WriteFile(filepath.Join(f.native, "existing.txt"), []byte("preserve host\n"), 0600))
			err := f.p.FastForward(ctx, "MGIT-317", f.tip)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "--commit "+f.tip)
			if mode == "symlink" {
				require.Contains(t, err.Error(), "ln -s -- 'base-link' './existing.txt'")
			} else {
				require.Contains(t, err.Error(), "mgit restore './existing.txt' --commit "+f.base)
				if mode == "executable" {
					require.Contains(t, err.Error(), "chmod 700 './existing.txt'")
				} else {
					require.NotContains(t, err.Error(), "chmod 700")
				}
			}
			backup := filepath.Join(t.TempDir(), "backup")
			require.NoError(t, os.Rename(filepath.Join(f.native, "existing.txt"), backup))
			repo, err := f.p.target(ctx, "MGIT-317")
			require.NoError(t, err)
			defer func() { _ = repo.Close() }()
			restore := service.NewRestoreService(repo, gitstore.NewCommitStore(repo), f.native, f.idx)
			if mode == "symlink" {
				require.NoError(t, os.Symlink("base-link", filepath.Join(f.native, "existing.txt")))
			} else {
				_, err = restore.RestoreFile(ctx, "./existing.txt", f.base)
				require.NoError(t, err)
				if mode == "executable" {
					require.NoError(t, os.Chmod(filepath.Join(f.native, "existing.txt"), 0700)) //nolint:gosec // G302: exercise the executable mode required by projection
				}
			}
			_, err = restore.Unstage(ctx, []string{"existing.txt"})
			require.NoError(t, err)
			require.NoError(t, f.p.FastForward(ctx, "MGIT-317", f.tip))
			data, err := readProjectionFile(filepath.Dir(backup), "backup")
			require.NoError(t, err)
			require.Equal(t, "preserve host\n", string(data))
			data, err = readProjectionFile(f.native, "existing.txt")
			require.NoError(t, err)
			require.Equal(t, "guest\n", string(data))
		})
	}
}

func TestLandProjection_RecoveryCannotInventAdmission(t *testing.T) {
	f := newProjectionFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.native, "existing.txt"), []byte("host edit\n"), 0600))
	err := f.p.FastForward(context.Background(), "MGIT-317", f.tip)
	require.ErrorContains(t, err, "recovery checkpoint cannot be verified")
	require.ErrorContains(t, err, "not an admitted task commit")
	require.NotContains(t, err.Error(), "RECOVERY-1")
	require.NotContains(t, err.Error(), "new empty directory")
	require.NotContains(t, err.Error(), "run mgit restore")
}

func readProjectionFile(dir string, parts ...string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(filepath.Join(parts...))
}
