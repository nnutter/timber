package quotas

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWarmerRechecksOnlyUnusedServicesAndContinuesPastErrors(t *testing.T) {
	t.Run("rechecks only the unused service", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("PATH", dir)
		codex := filepath.Join(dir, "codex")
		require.NoError(t, os.WriteFile(codex, []byte("#!/bin/sh\nexit 0\n"), 0o700))

		var rechecked []string
		snapshot := Snapshot{Reports: []Report{
			{ID: googleID + "-gemini", OK: true, Limits: []Limit{{Label: "5 hours", Window: 5 * time.Hour, Percent: 10}}},
			{ID: codexID, OK: true, Limits: []Limit{{Label: "5 hours", Window: 5 * time.Hour}}},
		}}
		synctest.Test(t, func(t *testing.T) {
			warm := NewWarmer(func(_ context.Context, ids ...string) (Snapshot, error) {
				rechecked = append(rechecked, ids...)
				return snapshot, nil
			})
			require.NoError(t, warm(t.Context(), snapshot))
		})
		assert.Equal(t, []string{codexID}, rechecked)
	})

	t.Run("warms codex even if antigravity fails", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("PATH", dir)
		antigravity := filepath.Join(dir, "antigravity")
		codex := filepath.Join(dir, "codex")
		require.NoError(t, os.WriteFile(antigravity, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$0.args\"\nexit 1\n"), 0o700))
		require.NoError(t, os.WriteFile(codex, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$0.args\"\n"), 0o700))

		var rechecked []string
		snapshot := Snapshot{Reports: []Report{
			{ID: googleID + "-gemini", OK: true, Limits: []Limit{{Label: "5 hours", Window: 5 * time.Hour}}},
			{ID: codexID, OK: true, Limits: []Limit{{Label: "5 hours", Window: 5 * time.Hour}}},
		}}
		synctest.Test(t, func(t *testing.T) {
			warm := NewWarmer(func(_ context.Context, ids ...string) (Snapshot, error) {
				rechecked = append(rechecked, ids...)
				return snapshot, nil
			})
			err := warm(t.Context(), snapshot)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "warm antigravity")
		})
		assert.Equal(t, []string{googleID, codexID}, rechecked)
		googleArgs, err := os.ReadFile(antigravity + ".args")
		require.NoError(t, err)
		assert.Equal(t, "--model\ngemini-4-hydrogen-low\n--prompt\nReply OK.\n", string(googleArgs))
		got, err := os.ReadFile(codex + ".args")
		require.NoError(t, err)
		assert.Equal(t, "exec\n--ephemeral\n--skip-git-repo-check\n-m\ngpt-6-luna\n-c\nmodel_reasoning_effort=low\n-c\nmodel_verbosity=low\n-c\nmodel_reasoning_summary=none\n-c\nservice_tier=default\nReply OK.\n", string(got))
	})
}
