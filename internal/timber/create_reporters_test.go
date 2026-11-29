package timber

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failCreateStatusWriter struct {
	writes int
	failAt int
	err    error
}

func (x *failCreateStatusWriter) Write(data []byte) (int, error) {
	x.writes++
	if x.writes == x.failAt {
		return 0, x.err
	}
	return len(data), nil
}

func TestCreateStopsWhenStatusWriteFails(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	const branch = "feature/status-error"
	writeErr := errors.New("write failed")
	output := &failCreateStatusWriter{failAt: 1, err: writeErr}
	reporters := CreateReporters{
		Created: func(output io.Writer, path string) error {
			_, err := fmt.Fprintln(output, "created "+path)
			return err
		},
	}
	_, err := repo.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, output, "", at(testRepoName, branch), "", false, "", reporters)
	require.ErrorIs(t, err, writeErr)
	repo.assertPathPresent(t, repo.worktreePath(branch))
}

func TestCreateIgnoresSetupWarningErrorsAndContinues(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	configFile := filepath.Join(resolvedTempDir(t), "not-a-directory")
	require.NoError(t, os.WriteFile(configFile, []byte("file"), 0o600))
	repo.runtime.ConfigHome = configFile
	reporters := testCreateReporters()
	var warnings []SetupKind
	reporters.SetupWarning = func(_ io.Writer, kind SetupKind, _ error) error {
		warnings = append(warnings, kind)
		return errors.New("warning write failed")
	}
	const branch = "feature/warning-error"
	path, err := repo.runtime.CreateManagedWorktree(t.Context(), &bytes.Buffer{}, io.Discard, "", at(testRepoName, branch), "", false, "", reporters)
	require.NoError(t, err)
	assert.Equal(t, repo.worktreePath(branch), path)
	assert.Equal(t, []SetupKind{SetupMiseTrust, SetupHKInstall}, warnings)
	repo.assertPathPresent(t, path)
}

func TestCreateRequiresReportersBeforeCreatingWorktree(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	const branch = "feature/no-reporter"
	_, err := repo.runtime.CreateManagedWorktree(t.Context(), nil, io.Discard, "", at(testRepoName, branch), "", false, "", CreateReporters{})
	require.ErrorContains(t, err, "create requires a worktree creation reporter")
	repo.assertPathMissing(t, repo.worktreePath(branch))
}
