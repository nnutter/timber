package timber_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber"
)

func TestRejectAtInWorktreeName(t *testing.T) {
	t.Parallel()
	require.NoError(t, timber.ValidateWorktreeName("feature/login"))
	require.NoError(t, timber.ValidateWorktreeName(""))
	err := timber.ValidateWorktreeName("foo@bar")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not contain @")
}
