package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBareReviewNeedsTerminal(t *testing.T) {
	t.Parallel()
	runtime := testRuntimeForHome(resolvedTempDir(t), resolvedTempDir(t))

	result := runTimberFromWithRuntime(t, runtime, runtime.HomeDirectory, "review")

	require.ErrorContains(t, result.err, "needs a terminal")
}
