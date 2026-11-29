package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFunctionalZshCreateHonorsDirectoryChangeOverrides(t *testing.T) {
	t.Parallel()
	target := resolvedTempDir(t)
	command := generatedZshCommand(t, `#!/bin/sh
if [ -n "${TIMBER_CREATE_PATH_FILE:-}" ]; then
    printf '%s\n' "$TARGET_DIR" > "$TIMBER_CREATE_PATH_FILE"
fi
printf '%s\n' "$@"
`, `source "$1"; shift; t create "$@" feature@repo || exit $?; pwd -P`)
	command.Args = append(command.Args, "--no-cd")
	command.Env = shellTestEnvironment(command.Env, "TARGET_DIR="+target)

	output, err := command.CombinedOutput()

	require.NoError(t, err, string(output))
	assert.Equal(t, "create\nfeature@repo\n"+command.Dir, strings.TrimSuffix(string(output), "\n"))
}
