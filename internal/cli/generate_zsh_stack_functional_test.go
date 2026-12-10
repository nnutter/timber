package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFunctionalZshStackAddAndInitChangeDirectory(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		subcmd     string
		noCD       bool
		invocation string
	}{
		{
			name:       "stack add changes directory",
			subcmd:     "add",
			invocation: `source "$1"; t stack add part-2 >/dev/null || exit $?; pwd -P`,
		},
		{
			name:       "stack add --no-cd stays in current directory",
			subcmd:     "add",
			noCD:       true,
			invocation: `source "$1"; start=$(pwd -P); t stack add --no-cd part-2 >/dev/null || exit $?; [ "$(pwd -P)" = "$start" ]`,
		},
		{
			name:       "stack init changes directory",
			subcmd:     "init",
			invocation: `source "$1"; t stack init part-1@repo >/dev/null || exit $?; pwd -P`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			target := filepath.Join(resolvedTempDir(t), "stacked worktree")
			require.NoError(t, os.Mkdir(target, 0o755))
			command := generatedZshCommand(t, `#!/bin/sh
[ "$1" = stack ] || exit 98
[ "$2" = "$EXPECTED_SUBCMD" ] || exit 97
for arg in "$@"; do
    [ "$arg" != "--no-cd" ] || exit 96
done
if [ -n "${TIMBER_CREATE_PATH_FILE:-}" ]; then
    printf '%s\n' "$TARGET_DIR" > "$TIMBER_CREATE_PATH_FILE"
fi
`, tc.invocation)
			command.Env = shellTestEnvironment(command.Env, "TARGET_DIR="+target, "EXPECTED_SUBCMD="+tc.subcmd)

			output, err := command.CombinedOutput()
			require.NoError(t, err, string(output))
			if !tc.noCD {
				assert.Equal(t, target, strings.TrimSpace(string(output)))
			}
		})
	}
}

func TestFunctionalZshStackRemoveChangesToHomeWhenCurrentRemoved(t *testing.T) {
	t.Parallel()

	for _, subcmd := range []string{"rm", "prune", "clean"} {
		t.Run(subcmd, func(t *testing.T) {
			t.Parallel()
			homeDir := resolvedTempDir(t)
			removedDir := filepath.Join(resolvedTempDir(t), "removed-layer")
			require.NoError(t, os.Mkdir(removedDir, 0o755))

			command := generatedZshCommand(t, `#!/bin/sh
[ "$1" = stack ] || exit 98
[ "$2" = "$EXPECTED_SUBCMD" ] || exit 97
rmdir "$REMOVED_DIR" || exit 96
`, `source "$1"; cd "$REMOVED_DIR" || exit $?; t stack "$EXPECTED_SUBCMD" || exit $?; pwd -P`)
			command.Env = shellTestEnvironment(command.Env, "HOME="+homeDir, "REMOVED_DIR="+removedDir, "EXPECTED_SUBCMD="+subcmd)

			output, err := command.CombinedOutput()
			require.NoError(t, err, string(output))
			assert.Equal(t, homeDir, strings.TrimSpace(string(output)))
		})
	}
}
