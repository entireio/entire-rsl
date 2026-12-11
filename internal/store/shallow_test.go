package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gittuf/gittuf/pkg/githash"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitCommitIn makes a repository with the git binary in format and returns
// the ID of its one commit.
func gitCommitIn(t *testing.T, format string) (dir, id string) {
	t.Helper()

	dir = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=Jane Doe", "-c", "user.email=jane.doe@example.com"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	run("init", "--quiet", "--object-format="+format)
	run("commit", "--quiet", "--allow-empty", "-m", "first")
	return dir, run("rev-parse", "HEAD")
}

func TestShallowBoundaryInBothFormats(t *testing.T) {
	t.Parallel()

	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()

			dir, id := gitCommitIn(t, format)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "shallow"), []byte(id+"\n"), 0o600))
			h, err := githash.NewHash(id)
			require.NoError(t, err)

			shallow, err := open(t, dir).IsShallowBoundary(h)
			require.NoError(t, err)
			assert.True(t, shallow)
		})
	}
}

// A SHA-1 width entry in a SHA-256 repository's shallow file can name no
// commit there. The boundary check fails closed instead of reading past it.
func TestShallowBoundaryRefusesAnEntryOfTheOtherWidth(t *testing.T) {
	t.Parallel()

	dir, id := gitCommitIn(t, "sha256")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "shallow"), []byte(id[:40]+"\n"), 0o600))
	h, err := githash.NewHash(id)
	require.NoError(t, err)

	_, err = open(t, dir).IsShallowBoundary(h)
	require.Error(t, err)
}
