package store

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/entireio/entire-rsl/internal/testutil"
	"github.com/gittuf/gittuf/experimental/gittuf"
	verifyopts "github.com/gittuf/gittuf/experimental/gittuf/options/verify"
	"github.com/gittuf/gittuf/pkg/githash"
	"github.com/gittuf/gittuf/pkg/gitinterface"
	"github.com/gittuf/gittuf/pkg/gitstore"
	"github.com/gittuf/gittuf/pkg/rsl"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	cleanup := testutil.IsolateGitConfig()
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func open(t *testing.T, dir string) *Store {
	t.Helper()

	repo, err := gogit.PlainOpen(dir)
	require.NoError(t, err)
	s, err := New(repo)
	require.NoError(t, err)
	return s
}

// rslEntryIDs walks the RSL from its tip and returns every entry ID.
func rslEntryIDs(t *testing.T, s gitstore.Storer) []githash.Hash {
	t.Helper()

	entry, err := rsl.GetLatestEntry(s)
	require.NoError(t, err)

	var ids []githash.Hash
	for {
		ids = append(ids, entry.GetID())
		entry, err = rsl.GetParentForEntry(s, entry)
		if errors.Is(err, rsl.ErrRSLEntryNotFound) {
			return ids
		}
		require.NoError(t, err)
	}
}

// requireSame asserts that both stores return the same value and error
// presence for one call.
func requireSame[T any](t *testing.T, call string, want T, wantErr error, got T, gotErr error) {
	t.Helper()

	if wantErr != nil {
		require.Error(t, gotErr, call)
		return
	}
	require.NoError(t, gotErr, call)
	assert.Equal(t, want, got, call)
}

func TestMatchesGitinterfaceOnScenario(t *testing.T) {
	t.Parallel()

	sc := testutil.NewScenario(t)
	ref := sc.Git
	got := open(t, sc.Dir)

	ids := rslEntryIDs(t, ref)
	require.NotEmpty(t, ids)

	var commits []githash.Hash
	for _, id := range ids {
		commits = append(commits, id)

		wantInfo, wantErr := ref.GetCommitInfo(id)
		gotInfo, gotErr := got.GetCommitInfo(id)
		requireSame(t, "GetCommitInfo "+id.String(), wantInfo, wantErr, gotInfo, gotErr)

		wantPayload, wantSig, wantErr := ref.GetObjectSignature(id)
		gotPayload, gotSig, gotErr := got.GetObjectSignature(id)
		requireSame(t, "GetObjectSignature payload", wantPayload, wantErr, gotPayload, gotErr)
		requireSame(t, "GetObjectSignature signature", wantSig, wantErr, gotSig, gotErr)
	}

	refs := []string{"refs/heads/main", "refs/heads/feature", "refs/heads/rogue", "refs/heads/fixed", "refs/tags/v1.0.0", rsl.Ref, testutil.PolicyRef, testutil.PolicyStagingRef, testutil.CheckpointRef(testutil.CheckpointULID), "refs/heads/missing", "HEAD"}
	for _, name := range refs {
		wantTip, wantErr := ref.GetReference(name)
		gotTip, gotErr := got.GetReference(name)
		requireSame(t, "GetReference "+name, wantTip, wantErr, gotTip, gotErr)
		if errors.Is(wantErr, gitstore.ErrReferenceNotFound) {
			require.ErrorIs(t, gotErr, gitstore.ErrReferenceNotFound, name)
		}
		if wantErr == nil {
			commits = append(commits, wantTip)
		}
	}

	policyTip, err := ref.GetReference(testutil.PolicyRef)
	require.NoError(t, err)
	policyCommit, err := ref.GetCommitInfo(policyTip)
	require.NoError(t, err)
	policyTree := policyCommit.TreeID

	wantFiles, wantErr := ref.GetAllFilesInTree(policyTree)
	gotFiles, gotErr := got.GetAllFilesInTree(policyTree)
	requireSame(t, "GetAllFilesInTree", wantFiles, wantErr, gotFiles, gotErr)

	wantEntries, wantErr := ref.GetEntriesInTree(policyTree)
	gotEntries, gotErr := got.GetEntriesInTree(policyTree)
	requireSame(t, "GetEntriesInTree", wantEntries, wantErr, gotEntries, gotErr)

	for path, blob := range wantFiles {
		wantID, wantErr := ref.GetPathIDInTree(policyTree, path)
		gotID, gotErr := got.GetPathIDInTree(policyTree, path)
		requireSame(t, "GetPathIDInTree "+path, wantID, wantErr, gotID, gotErr)

		wantBlob, wantErr := ref.ReadBlob(blob)
		gotBlob, gotErr := got.ReadBlob(blob)
		requireSame(t, "ReadBlob "+path, wantBlob, wantErr, gotBlob, gotErr)
	}
	_, wantErr = ref.GetPathIDInTree(policyTree, "no/such/path")
	_, gotErr = got.GetPathIDInTree(policyTree, "no/such/path")
	require.Error(t, wantErr)
	require.ErrorIs(t, gotErr, gitinterface.ErrTreeDoesNotHavePath)

	for _, a := range commits {
		for _, b := range commits {
			wantKnows, wantErr := ref.KnowsCommit(a, b)
			gotKnows, gotErr := got.KnowsCommit(a, b)
			requireSame(t, "KnowsCommit "+a.String()+" "+b.String(), wantKnows, wantErr, gotKnows, gotErr)
		}
	}

	for _, pair := range [][2]githash.Hash{{sc.TrailerCommit, sc.MainFirst}, {sc.TrailerCommit, nil}, {sc.MainSecond, sc.TrailerCommit}, {ids[0], ids[len(ids)-1]}} {
		wantRange, wantErr := ref.GetCommitsBetweenRange(pair[0], pair[1])
		gotRange, gotErr := got.GetCommitsBetweenRange(pair[0], pair[1])
		requireSame(t, "GetCommitsBetweenRange", wantRange, wantErr, gotRange, gotErr)
	}

	for _, c := range []githash.Hash{sc.MainFirst, sc.MainSecond, sc.TrailerCommit, policyTip} {
		wantPaths, wantErr := ref.GetFilePathsChangedByCommit(c)
		gotPaths, gotErr := got.GetFilePathsChangedByCommit(c)
		requireSame(t, "GetFilePathsChangedByCommit "+c.String(), wantPaths, wantErr, gotPaths, gotErr)
	}

	wantEmpty, err := ref.EmptyTree()
	require.NoError(t, err)
	gotEmpty, err := got.EmptyTree()
	require.NoError(t, err)
	assert.Equal(t, wantEmpty, gotEmpty)
	assert.Equal(t, ref.ZeroHash(), got.ZeroHash())
}

func TestTagTargetAndSignatureOnTagObjects(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	commit := r.Commit("refs/heads/main", "tagged")
	gitCmd(t, r.Dir, "tag", "-a", "-m", "annotated", "v1", commit.String())
	gitCmd(t, r.Dir, "tag", "-a", "-m", "chained", "v1-chain", "v1")

	got := open(t, r.Dir)
	for _, name := range []string{"refs/tags/v1", "refs/tags/v1-chain"} {
		tagID, err := r.Git.GetReference(name)
		require.NoError(t, err)

		wantTarget, wantErr := r.Git.GetTagTarget(tagID)
		gotTarget, gotErr := got.GetTagTarget(tagID)
		requireSame(t, "GetTagTarget "+name, wantTarget, wantErr, gotTarget, gotErr)
		assert.Equal(t, commit, gotTarget)

		wantPayload, wantSig, wantErr := r.Git.GetObjectSignature(tagID)
		gotPayload, gotSig, gotErr := got.GetObjectSignature(tagID)
		requireSame(t, "GetObjectSignature payload", wantPayload, wantErr, gotPayload, gotErr)
		requireSame(t, "GetObjectSignature signature", wantSig, wantErr, gotSig, gotErr)
	}

	blob, err := r.Git.WriteBlob([]byte("x"))
	require.NoError(t, err)
	_, _, err = got.GetObjectSignature(blob)
	assert.ErrorIs(t, err, gitinterface.ErrNotCommitOrTag)
}

func TestTagTargetPeelsToTreesAndBlobs(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	commit := r.Commit("refs/heads/main", "tagged")
	blob, err := r.Git.WriteBlob([]byte("tagged blob\n"))
	require.NoError(t, err)
	tree, err := r.Git.WriteTree([]gitinterface.TreeEntry{gitinterface.NewEntryBlob("tagged.txt", blob)})
	require.NoError(t, err)

	gitCmd(t, r.Dir, "tag", "-a", "-m", "on a blob", "blob", blob.String())
	gitCmd(t, r.Dir, "tag", "-a", "-m", "on a tree", "tree", tree.String())
	gitCmd(t, r.Dir, "tag", "-a", "-m", "chained", "blob-chain", "blob")

	tagID := func(name string) githash.Hash {
		id, err := r.Git.GetReference("refs/tags/" + name)
		require.NoError(t, err)
		return id
	}

	tests := []struct {
		name string
		id   githash.Hash
		want githash.Hash
	}{
		{name: "tag on a blob", id: tagID("blob"), want: blob},
		{name: "tag on a tree", id: tagID("tree"), want: tree},
		{name: "chained tag on a blob", id: tagID("blob-chain"), want: blob},
		{name: "blob", id: blob, want: blob},
		{name: "tree", id: tree, want: tree},
		{name: "commit", id: commit, want: commit},
	}

	got := open(t, r.Dir)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			wantTarget, wantErr := r.Git.GetTagTarget(tt.id)
			gotTarget, gotErr := got.GetTagTarget(tt.id)
			requireSame(t, "GetTagTarget", wantTarget, wantErr, gotTarget, gotErr)
			assert.Equal(t, tt.want, gotTarget)
		})
	}

	missing, err := githash.NewHash(strings.Repeat("ab", 20))
	require.NoError(t, err)
	_, err = got.GetTagTarget(missing)
	assert.ErrorIs(t, err, plumbing.ErrObjectNotFound)
}

func TestFilePathsChangedByMergeMatchesGitinterface(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	base := r.Commit("refs/heads/main", "base")
	left := r.Commit("refs/heads/main", "left")
	r.SetRef("refs/heads/side", base)
	right := r.Commit("refs/heads/side", "right")

	leftCommit, err := r.Git.GetCommitInfo(left)
	require.NoError(t, err)
	rightCommit, err := r.Git.GetCommitInfo(right)
	require.NoError(t, err)
	leftTree, rightTree := leftCommit.TreeID, rightCommit.TreeID

	got := open(t, r.Dir)
	for name, tree := range map[string]githash.Hash{"tree of last parent": rightTree, "tree of first parent": leftTree} {
		merge := gitCmd(t, r.Dir, "commit-tree", tree.String(), "-p", left.String(), "-p", right.String(), "-m", "merge")
		mergeID, err := githash.NewHash(merge)
		require.NoError(t, err)

		wantPaths, wantErr := r.Git.GetFilePathsChangedByCommit(mergeID)
		gotPaths, gotErr := got.GetFilePathsChangedByCommit(mergeID)
		requireSame(t, name, wantPaths, wantErr, gotPaths, gotErr)
	}
}

func TestVerificationMatchesGitinterface(t *testing.T) {
	t.Parallel()

	sc := testutil.NewScenario(t)
	want := gittuf.NewStorerRepository(sc.Git)
	got := gittuf.NewStorerRepository(open(t, sc.Dir))

	for _, ref := range []string{"refs/heads/main", "refs/heads/feature", "refs/heads/rogue", "refs/heads/fixed", "refs/tags/v1.0.0", testutil.CheckpointRef(testutil.CheckpointULID)} {
		wantTip, wantErr := want.VerifyRef(t.Context(), ref, verifyopts.WithLatestOnly())
		gotTip, gotErr := got.VerifyRef(t.Context(), ref, verifyopts.WithLatestOnly())
		requireSame(t, "VerifyRef "+ref, wantTip, wantErr, gotTip, gotErr)

		first, _, err := rsl.GetFirstReferenceUpdaterEntryForRef(sc.Git, ref)
		require.NoError(t, err)
		wantTip, wantErr = want.VerifyRefFromEntry(t.Context(), ref, first.GetID())
		gotTip, gotErr = got.VerifyRefFromEntry(t.Context(), ref, first.GetID())
		requireSame(t, "VerifyRefFromEntry "+ref, wantTip, wantErr, gotTip, gotErr)
	}
}

func TestWritesAreRefused(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	tip := r.Commit("refs/heads/main", "only")
	s := open(t, r.Dir)

	_, err := s.WriteBlob([]byte("x"))
	require.ErrorIs(t, err, ErrReadOnly)
	_, err = s.WriteTree(nil)
	require.ErrorIs(t, err, ErrReadOnly)
	_, err = s.Commit(tip, "refs/heads/main", "m", false)
	require.ErrorIs(t, err, ErrReadOnly)
	_, err = s.CommitUsingSpecificKey(tip, "refs/heads/main", "m", nil)
	require.ErrorIs(t, err, ErrReadOnly)
	_, err = s.GetMergeTree(tip, tip)
	require.ErrorIs(t, err, ErrReadOnly)
	require.ErrorIs(t, s.SetReference("refs/heads/x", tip), ErrReadOnly)
	require.ErrorIs(t, s.DeleteReference("refs/heads/main"), ErrReadOnly)
	require.ErrorIs(t, s.CheckAndSetReference("refs/heads/main", tip, tip), ErrReadOnly)
	require.ErrorIs(t, s.CheckAndDeleteReference("refs/heads/main", tip), ErrReadOnly)

	cause := errors.New("cause")
	err = s.ResetDueToError(cause, "refs/heads/main", tip)
	require.ErrorIs(t, err, cause)
	require.ErrorIs(t, err, ErrReadOnly)

	stillTip, err := r.Git.GetReference("refs/heads/main")
	require.NoError(t, err)
	assert.Equal(t, tip, stillTip)
}

func TestGetReferenceRejectsRevisionExpressions(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	r.Commit("refs/heads/main", "only")
	s := open(t, r.Dir)

	for _, name := range []string{"main", "main~1", "refs/heads/main..x", "-main", ""} {
		_, err := s.GetReference(name)
		require.ErrorIs(t, err, ErrNotFullReference, name)
	}
}

func TestLookupConfig(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	gitCmd(t, r.Dir, "config", "gitsign.rekor", "https://rekor.example")
	s := open(t, r.Dir)

	for _, key := range []gitstore.ConfigKey{gitstore.ConfigUserName, gitstore.ConfigGPGFormat, gitstore.ConfigGitsignRekor, gitstore.ConfigCacheAutomatic, "remote.origin.url"} {
		want, wantOK, wantErr := r.Git.LookupConfig(key)
		got, gotOK, gotErr := s.LookupConfig(key)
		requireSame(t, "LookupConfig "+string(key), want, wantErr, got, gotErr)
		assert.Equal(t, wantOK, gotOK, string(key))
	}
}

func TestLookupConfigReadsWorktreeConfig(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	gitCmd(t, r.Dir, "config", "core.repositoryformatversion", "1")
	gitCmd(t, r.Dir, "config", "extensions.worktreeConfig", "true")
	gitCmd(t, r.Dir, "config", "gitsign.rekor", "https://base.example")
	gitCmd(t, r.Dir, "config", "--worktree", "gitsign.rekor", "https://worktree.example")
	gitCmd(t, r.Dir, "config", "--worktree", "remote.origin.url", "https://worktree.example/repo")
	s := open(t, r.Dir)

	for _, key := range []gitstore.ConfigKey{gitstore.ConfigUserName, gitstore.ConfigGitsignRekor, "remote.origin.url", "extensions.worktreeConfig"} {
		want, wantOK, wantErr := r.Git.LookupConfig(key)
		got, gotOK, gotErr := s.LookupConfig(key)
		requireSame(t, "LookupConfig "+string(key), want, wantErr, got, gotErr)
		assert.Equal(t, wantOK, gotOK, string(key))
	}
}

func TestLookupConfigInLinkedWorktree(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	r.Commit("refs/heads/main", "only")
	wt := r.AddWorktree(t, "main")
	gitCmd(t, r.Dir, "config", "core.repositoryformatversion", "1")
	gitCmd(t, r.Dir, "config", "extensions.worktreeConfig", "true")
	gitCmd(t, r.Dir, "config", "gitsign.rekor", "https://base.example")
	gitCmd(t, r.Dir, "config", "remote.origin.url", "https://base.example/repo")
	gitCmd(t, wt, "config", "--worktree", "gitsign.rekor", "https://worktree.example")
	s := open(t, wt)

	for key, want := range map[gitstore.ConfigKey]string{
		gitstore.ConfigGitsignRekor: "https://worktree.example",
		"remote.origin.url":         "https://base.example/repo",
		"extensions.worktreeConfig": "true",
	} {
		got, ok, err := s.LookupConfig(key)
		require.NoError(t, err, string(key))
		assert.True(t, ok, string(key))
		assert.Equal(t, want, got, string(key))
		assert.Equal(t, gitCmd(t, wt, "config", "--get", string(key)), got, "git agrees on %s", key)
	}
}

func TestRawConfigIgnoresWorktreeConfigWithoutTheExtension(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	gitCmd(t, r.Dir, "config", "gitsign.rekor", "https://base.example")
	require.NoError(t, os.WriteFile(filepath.Join(r.Dir, ".git", "config.worktree"), []byte("[gitsign]\n\trekor = https://worktree.example\n"), 0o600))
	s := open(t, r.Dir)

	got, ok, err := s.LookupConfig(gitstore.ConfigGitsignRekor)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "https://base.example", got, "git reads config.worktree only with extensions.worktreeConfig")
}

func TestReferencesAndCommitInfo(t *testing.T) {
	t.Parallel()

	sc := testutil.NewScenario(t)
	s := open(t, sc.Dir)

	refs, err := s.References("refs/heads/")
	require.NoError(t, err)
	var names []string
	for _, ref := range refs {
		names = append(names, ref.Name)
	}
	assert.Equal(t, []string{"refs/heads/feature", "refs/heads/fixed", "refs/heads/main", "refs/heads/rogue"}, names)

	info, err := s.CommitInfo(sc.TrailerCommit)
	require.NoError(t, err)
	assert.Equal(t, "Jane Doe", info.Committer.Name)
	assert.Contains(t, info.Message, "Entire-Checkpoint: "+testutil.CheckpointULID)
}

func TestHasObject(t *testing.T) {
	t.Parallel()

	sc := testutil.NewScenario(t)
	s := open(t, sc.Dir)

	ok, err := s.HasObject(sc.TrailerCommit)
	require.NoError(t, err)
	assert.True(t, ok)

	missing, err := githash.NewHash(strings.Repeat("ab", 20))
	require.NoError(t, err)
	ok, err = s.HasObject(missing)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestOversizedBlobIsRefused(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	blob, err := r.Git.WriteBlob(make([]byte, 1024))
	require.NoError(t, err)
	s := open(t, r.Dir)
	s.limits.blob = 1023

	_, err = s.ReadBlob(blob)

	require.ErrorIs(t, err, ErrObjectTooLarge)
	var objErr *ObjectError
	require.ErrorAs(t, err, &objErr)
}

func TestOversizedNestedTreeIsRefusedWhenDiffing(t *testing.T) {
	t.Parallel()

	r := testutil.NewRepo(t)
	parent := r.Commit("refs/heads/main", "parent")

	var entries []gitinterface.TreeEntry
	for i := range 50 {
		blob, err := r.Git.WriteBlob([]byte{byte(i)})
		require.NoError(t, err)
		entries = append(entries, gitinterface.NewEntryBlob("dir/sub/file"+strings.Repeat("x", i), blob))
	}
	tree, err := r.Git.WriteTree(entries)
	require.NoError(t, err)
	merge := gitCmd(t, r.Dir, "commit-tree", tree.String(), "-p", parent.String(), "-m", "big subtree")
	commit, err := githash.NewHash(merge)
	require.NoError(t, err)

	s := open(t, r.Dir)
	s.limits.tree = 512

	_, err = s.GetFilePathsChangedByCommit(commit)

	require.ErrorIs(t, err, ErrObjectTooLarge)
}

func TestWalksStopWhenContextIsDone(t *testing.T) {
	t.Parallel()

	sc := testutil.NewScenario(t)
	s := open(t, sc.Dir).WithContext(cancelled(t))

	_, err := s.GetCommitsBetweenRange(sc.TrailerCommit, nil)
	require.ErrorIs(t, err, context.Canceled)

	_, err = s.KnowsCommit(sc.TrailerCommit, sc.MainFirst)
	require.ErrorIs(t, err, context.Canceled)

	policyTip, err := sc.Git.GetReference(testutil.PolicyRef)
	require.NoError(t, err)
	_, err = s.GetFilePathsChangedByCommit(policyTip)
	require.ErrorIs(t, err, context.Canceled)
}

func cancelled(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}
