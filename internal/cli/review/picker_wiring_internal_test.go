package cli

import (
	"encoding/json/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/display"
)

func TestBareReviewNeedsTerminal(t *testing.T) {
	t.Parallel()
	dir := featureRepo(t)

	out, terminal, err := execute(t, dir)

	require.ErrorContains(t, err, "needs a terminal")
	assert.Empty(t, out)
	assert.Contains(t, terminal, "timber review status or timber review commits")
}

func TestBareReviewJSONNeedsSubcommand(t *testing.T) {
	t.Parallel()
	dir := featureRepo(t)

	out, terminal, err := execute(t, dir, "--json")

	require.ErrorContains(t, err, "needs a subcommand")
	assert.Empty(t, terminal)
	var failed display.ErrorResult
	require.NoError(t, json.Unmarshal([]byte(out), &failed))
	assert.Equal(t, "review", failed.Command)
	assert.Equal(t, "error", failed.Status)
	assert.Contains(t, failed.Error, "timber review status --json")
}
