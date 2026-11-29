package git

import (
	"context"
	"io/fs"
	"os"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/stretchr/testify/require"
)

func TestDeliveryReportsUnreadableHistory(t *testing.T) {
	repo, faults, tip := faultRepoWithCommit(t)
	branch, err := repo.CurrentBranch()
	require.NoError(t, err)
	ctx := context.Background()
	merge := NewMergeStore(repo)
	faults.failGetObject = true

	// Even delivery of the current tip still needs a readable tree.
	require.ErrorContains(t, merge.FastForwardDelivered(ctx, branch, tip), "get HEAD commit")
	require.ErrorContains(t, merge.VerifyDelivered(ctx, tip), "get HEAD commit")
	head, entry, err := repo.ProjectionRecoveryCheckpoint("a.go")
	require.ErrorContains(t, err, "get HEAD commit")
	require.Empty(t, head)
	require.Nil(t, entry)

	faults.failGetObject = false
	current, err := repo.Head()
	require.NoError(t, err)
	require.Equal(t, tip, current)
	data, err := fs.ReadFile(os.DirFS(repo.Root()), "a.go")
	require.NoError(t, err)
	require.Equal(t, "package a\n", string(data))
	require.NoError(t, merge.VerifyDelivered(ctx, tip))
}

func TestDeliveryReadbackNeedsResolvableHead(t *testing.T) {
	repo, faults, tip := faultRepoWithCommit(t)
	faults.failGetReference = true
	require.Error(t, NewMergeStore(repo).VerifyDelivered(context.Background(), tip))
	head, entry, err := repo.ProjectionRecoveryCheckpoint("a.go")
	require.Error(t, err)
	require.Empty(t, head)
	require.Nil(t, entry)

	faults.failGetReference = false
	head, entry, err = repo.ProjectionRecoveryCheckpoint("a.go")
	require.NoError(t, err)
	require.Equal(t, tip, head)
	require.NotNil(t, entry)
	require.Equal(t, "a.go", entry.Path)
	require.True(t, entry.TargetExists)
}

func TestFastForwardDeliveredLosesCommitBetweenReads(t *testing.T) {
	for _, olderTarget := range []bool{false, true} {
		name := "current target"
		if olderTarget {
			name = "older target"
		}
		t.Run(name, func(t *testing.T) {
			repo, faults, base := faultRepoWithCommit(t)
			head := createCommitWithFile(t, repo, "a.go", "new contents", "MGIT-9.2")
			branch, err := repo.CurrentBranch()
			require.NoError(t, err)
			target := head
			if olderTarget {
				target = base
			}
			merge := NewMergeStore(repo)
			faults.failHash = plumbing.NewHash(head)
			faults.allowHashReads = 1
			err = merge.FastForwardDelivered(t.Context(), branch, target)
			faults.failHash = plumbing.ZeroHash
			require.Error(t, err)
			if olderTarget {
				require.ErrorContains(t, err, "native projection history")
			} else {
				require.ErrorContains(t, err, "specific hash")
			}
			current, err := repo.Head()
			require.NoError(t, err)
			require.Equal(t, head, current)
			data, err := fs.ReadFile(os.DirFS(repo.Root()), "a.go")
			require.NoError(t, err)
			require.Equal(t, "new contents", string(data))
			err = merge.FastForwardDelivered(t.Context(), branch, target)
			if olderTarget {
				var div *ProjectionDivergenceError
				require.ErrorAs(t, err, &div)
				require.Equal(t, base, div.GuestBase)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
