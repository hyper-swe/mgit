package service

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hyper-swe/mgit/internal/model"
	"github.com/hyper-swe/mgit/internal/sandboxd/land"
)

// parentTreesByID answers with the file set of each parent commit.
type parentTreesByID map[string]map[string]string

func (p parentTreesByID) ParentFileSet(_ context.Context, id string) (map[string]string, error) {
	return p[id], nil
}

// TestLandOrch_ChecksTheNamesOfEveryCommit: the first commit adds a name that
// differs from another only in letter case, the second removes it. The end
// result is fine, the first commit is not, so nothing lands.
func TestLandOrch_ChecksTheNamesOfEveryCommit(t *testing.T) {
	const task = "MGIT-11.9.3"
	encode := func(o interface {
		Encode(plumbing.EncodedObject) error
	}) (string, []byte) {
		mem := &plumbing.MemoryObject{}
		require.NoError(t, o.Encode(mem))
		r, err := mem.Reader()
		require.NoError(t, err)
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		return mem.Hash().String(), data
	}
	text := []byte("text")
	blob := plumbing.ComputeHash(plumbing.BlobObject, text)
	pool := []land.Object{{Type: land.ObjBlob, Data: text}}
	tree := func(names ...string) string {
		entries := make([]object.TreeEntry, 0, len(names))
		for _, name := range names {
			entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Regular, Hash: blob})
		}
		id, data := encode(&object.Tree{Entries: entries})
		pool = append(pool, land.Object{Type: land.ObjTree, Data: data})
		return id
	}
	commit := func(treeID, parent string, diffs ...model.FileDiff) ClaimedCommit {
		when := time.Date(2026, 6, 17, 12, 0, 0, 0, time.UTC)
		who := object.Signature{Name: "agent-1", Email: "a@x", When: when}
		c := &object.Commit{Author: who, Committer: who, Message: "m", TreeHash: plumbing.NewHash(treeID)}
		if parent != "" {
			c.ParentHashes = []plumbing.Hash{plumbing.NewHash(parent)}
		}
		id, data := encode(c)
		pool = append(pool, land.Object{Type: land.ObjCommit, Data: data})
		tid, err := model.ParseTaskID(task)
		require.NoError(t, err)
		claimed := &model.Commit{CommitID: id, ParentID: parent, Message: "m", CreatedAt: when, TreeHash: treeID,
			AgentID: "agent-1", TaskID: tid, FileDiffs: diffs, ContentHashVersion: model.ContentHashV2}
		claimed.ContentHash = claimed.ComputeContentHash()
		return ClaimedCommit{Commit: claimed}
	}
	one, both := tree("NOTE"), tree("NOTE", "note")
	base := commit(one, "", model.FileDiff{Path: "NOTE", Operation: model.DiffAdded, NewHash: blob.String()})
	adds := commit(both, base.Commit.CommitID, model.FileDiff{Path: "note", Operation: model.DiffAdded, NewHash: blob.String()})
	removes := commit(one, adds.Commit.CommitID, model.FileDiff{Path: "note", Operation: model.DiffDeleted, OldHash: blob.String()})
	parents := parentTreesByID{
		base.Commit.CommitID: {"NOTE": blob.String()},
		adds.Commit.CommitID: {"NOTE": blob.String(), "note": blob.String()},
	}
	landAll := func(commits ...ClaimedCommit) (*fakePersister, error) {
		persist := &fakePersister{}
		orch, err := NewLandOrchestrator(&fakeLandStream{data: frame(pool)}, &fakeVerifier{}, persist, parents,
			&fakeEventAppender{}, fakePolicy{p: policyOff()}, land.DefaultLimits(), func() time.Time { return time.Unix(0, 0).UTC() })
		require.NoError(t, err)
		return persist, orch.Land(context.Background(), landReq(task, "sbx-1", commits...))
	}

	persist, err := landAll(base, adds, removes)

	require.ErrorIs(t, err, model.ErrLandVerificationFailed)
	assert.Contains(t, err.Error(), "note")
	assert.Zero(t, persist.called, "nothing lands")

	persist, err = landAll(base)
	require.NoError(t, err, "control: a commit without such a pair lands")
	assert.Equal(t, 1, persist.called)
}
