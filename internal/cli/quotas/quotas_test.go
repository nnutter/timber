package quotas

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/quotas"
)

func TestQuotasPrintsThePlanToSpendFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var fresh bool
	command := New(Dependencies{
		Now: func() time.Time { return now },
		Read: func(_ context.Context, force bool) (quotas.Snapshot, error) {
			fresh = force
			return quotas.Snapshot{FetchedAt: now, Reports: []quotas.Report{
				{Name: "Short", OK: true, Limits: []quotas.Limit{{
					Label: "Ten minutes", Percent: 50, Window: 10 * time.Minute, ResetsAt: now.Add(9 * time.Minute),
				}}},
				{Name: "Long", OK: true, Limits: []quotas.Limit{{
					Label: "Hour", Percent: 20, Window: time.Hour, ResetsAt: now.Add(30 * time.Minute),
				}}},
			}}, nil
		},
		Width: func(io.Writer) int { return 40 },
	})
	command.SetIn(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	var stdout bytes.Buffer
	command.SetOut(&stdout)
	command.SetArgs([]string{})

	require.NoError(t, command.ExecuteContext(t.Context()))

	text := ansi.Strip(stdout.String())
	longAt := strings.Index(text, "Long")
	shortAt := strings.Index(text, "Short")
	require.NotEqual(t, -1, longAt)
	require.NotEqual(t, -1, shortAt)
	assert.Less(t, longAt, shortAt)
	assert.True(t, fresh)
	assert.NotContains(t, text, "<1m ago")
}

func TestQuotasSaysWhenNothingIsSignedIn(t *testing.T) {
	t.Parallel()
	command := New(Dependencies{
		Read: func(context.Context, bool) (quotas.Snapshot, error) {
			return quotas.Snapshot{}, nil
		},
	})
	command.SetIn(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	var stdout bytes.Buffer
	command.SetOut(&stdout)

	require.NoError(t, command.ExecuteContext(t.Context()))
	assert.Contains(t, ansi.Strip(stdout.String()), "Nothing to report yet")
}

func TestQuotasReturnsAFailedRead(t *testing.T) {
	t.Parallel()
	command := New(Dependencies{
		Read: func(context.Context, bool) (quotas.Snapshot, error) {
			return quotas.Snapshot{}, errors.New("offline")
		},
	})
	command.SetIn(&bytes.Buffer{})
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})

	err := command.ExecuteContext(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "offline")
}

func TestQuotasTUINeedsATerminal(t *testing.T) {
	t.Parallel()
	command := New(Dependencies{
		Read: func(context.Context, bool) (quotas.Snapshot, error) {
			require.Fail(t, "read the services")
			return quotas.Snapshot{}, nil
		},
		RunTUI: func(context.Context, io.Reader, io.Writer, quotas.Reader, quotas.Warmer, ...string) error {
			require.Fail(t, "started the tui")
			return nil
		},
	})
	command.SetIn(&bytes.Buffer{})
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{"--tui"})

	err := command.ExecuteContext(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "terminal")
}

func TestQuotasJSONPrintsTheReportOnce(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	snapshot := quotas.Snapshot{FetchedAt: now, Reports: []quotas.Report{{
		ID: "plan", Name: "Plan", OK: true,
		Limits: []quotas.Limit{{Label: "Week", Percent: 10}},
	}}}
	var fresh bool
	command := New(Dependencies{
		Read: func(_ context.Context, force bool) (quotas.Snapshot, error) {
			fresh = force
			return snapshot, nil
		},
		Now:   func() time.Time { require.Fail(t, "read the clock for a JSON report"); return now },
		Width: func(io.Writer) int { require.Fail(t, "measured the terminal for a JSON report"); return 40 },
	})
	command.SetIn(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	var stdout bytes.Buffer
	command.SetOut(&stdout)
	command.SetArgs([]string{"--json"})

	require.NoError(t, command.ExecuteContext(t.Context()))

	encoded, err := quotas.Encode(snapshot)
	require.NoError(t, err)
	assert.True(t, fresh)
	assert.Equal(t, string(encoded)+"\n", stdout.String())
}

func TestQuotasJSONReturnsAFailedRead(t *testing.T) {
	t.Parallel()
	command := New(Dependencies{
		Read: func(context.Context, bool) (quotas.Snapshot, error) {
			return quotas.Snapshot{}, errors.New("offline")
		},
	})
	command.SetIn(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	var stdout bytes.Buffer
	command.SetOut(&stdout)
	command.SetArgs([]string{"--json"})

	err := command.ExecuteContext(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "offline")
	assert.NotContains(t, stdout.String(), "{")
}

func TestQuotasJSONAndTUICannotCombine(t *testing.T) {
	t.Parallel()
	command := New(Dependencies{
		Read: func(context.Context, bool) (quotas.Snapshot, error) {
			require.Fail(t, "read the services")
			return quotas.Snapshot{}, nil
		},
		RunTUI: func(context.Context, io.Reader, io.Writer, quotas.Reader, quotas.Warmer, ...string) error {
			require.Fail(t, "started the tui")
			return nil
		},
	})
	command.SetIn(&bytes.Buffer{})
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{"--json", "--tui"})

	err := command.ExecuteContext(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "json")
	assert.Contains(t, err.Error(), "tui")
}

func TestQuotasHidesOpenCodeRollingUnlessAsked(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	snapshot := quotas.Snapshot{FetchedAt: now, Reports: []quotas.Report{{
		ID: "opencode-go", Name: "OpenCode Go", OK: true,
		Limits: []quotas.Limit{
			{Label: "5 hours", Percent: 10},
			{Label: "Month", Percent: 20, Window: 30 * 24 * time.Hour, ResetsAt: now.Add(15 * 24 * time.Hour)},
		},
	}}}
	read := func(context.Context, bool) (quotas.Snapshot, error) {
		return snapshot, nil
	}

	hidden := quotasOutput(t, read)
	assert.NotContains(t, hidden, "5 hours")
	assert.Contains(t, hidden, "Month")
	encoded := quotasOutput(t, read, "--json")
	assert.NotContains(t, encoded, "5 hours")
	assert.Contains(t, encoded, "Month")
	shown := quotasOutput(t, read, "--rolling")
	assert.Contains(t, shown, "5 hours")
	assert.Contains(t, shown, "Month")

	var refreshed quotas.Snapshot
	command := New(Dependencies{
		Read:        read,
		Interactive: func(io.Reader) bool { return true },
		RunTUI: func(_ context.Context, _ io.Reader, _ io.Writer, read quotas.Reader, _ quotas.Warmer, _ ...string) error {
			var err error
			refreshed, err = read(t.Context(), true)
			return err
		},
	})
	command.SetIn(&bytes.Buffer{})
	command.SetOut(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	command.SetArgs([]string{"--tui"})
	require.NoError(t, command.ExecuteContext(t.Context()))
	require.Len(t, refreshed.Reports, 1)
	require.Len(t, refreshed.Reports[0].Limits, 1)
	assert.Equal(t, "Month", refreshed.Reports[0].Limits[0].Label)
}

func TestQuotasTUIPassesResumeArgs(t *testing.T) {
	t.Parallel()
	type testCase struct {
		name     string
		args     []string
		wantTail []string
	}
	for _, tc := range []testCase{
		{name: "default", args: []string{"--tui"}, wantTail: []string{"quotas", "--tui"}},
		{name: "rolling", args: []string{"--tui", "--rolling"}, wantTail: []string{"quotas", "--tui", "--rolling"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var gotResume []string
			command := New(Dependencies{
				Read:        func(context.Context, bool) (quotas.Snapshot, error) { return quotas.Snapshot{}, nil },
				Interactive: func(io.Reader) bool { return true },
				RunTUI: func(_ context.Context, _ io.Reader, _ io.Writer, _ quotas.Reader, _ quotas.Warmer, resume ...string) error {
					gotResume = resume
					return nil
				},
			})
			command.SetIn(&bytes.Buffer{})
			command.SetOut(&bytes.Buffer{})
			command.SetErr(&bytes.Buffer{})
			command.SetArgs(tc.args)

			require.NoError(t, command.ExecuteContext(t.Context()))
			require.GreaterOrEqual(t, len(gotResume), 1)
			if gotResume[0] != "timber" {
				assert.True(t, filepath.IsAbs(gotResume[0]), "program %q", gotResume[0])
			}
			assert.Equal(t, tc.wantTail, gotResume[1:])
		})
	}
}

func TestQuotasDoesNotWarmOutsideTUI(t *testing.T) {
	type testCase struct {
		name string
		args []string
	}
	for _, tc := range []testCase{
		{name: "default"},
		{name: "json", args: []string{"--json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			agent := filepath.Join(dir, "antigravity")
			const script = "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$0.args\"\n"
			require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
			var calls int
			command := New(Dependencies{
				Read: func(context.Context, bool) (quotas.Snapshot, error) {
					calls++
					return quotas.Snapshot{Reports: []quotas.Report{
						{ID: "google-ai-gemini-models", OK: true, Limits: []quotas.Limit{
							{Label: "5 hours", Window: 5 * time.Hour},
						}},
					}}, nil
				},
			})
			command.SetIn(&bytes.Buffer{})
			command.SetOut(&bytes.Buffer{})
			command.SetErr(&bytes.Buffer{})
			command.SetArgs(tc.args)

			require.NoError(t, command.ExecuteContext(t.Context()))
			assert.Equal(t, 1, calls)
			assert.NoFileExists(t, agent+".args")
		})
	}
}

func TestQuotasAutomaticallyWarmsAntigravityOnlyWhenStillAtZero(t *testing.T) {
	type usage struct {
		percent float64
		id      string
	}
	type testCase struct {
		name    string
		initial usage
		recheck []usage
		want    string
	}
	unused := usage{id: "google-ai-gemini-models"}
	for _, tc := range []testCase{
		{
			name: "Google AI window still unused", initial: unused,
			recheck: []usage{unused}, want: "--prompt\nare you there?\n",
		},
		{
			name: "Google AI window used during wait", initial: unused,
			recheck: []usage{{percent: 1, id: unused.id}},
		},
		{
			name: "original Google AI window missing", initial: unused,
			recheck: []usage{{id: "google-ai-another-group"}},
		},
		{
			name: "only Codex window unused", initial: usage{percent: 1, id: unused.id},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			agent := filepath.Join(dir, "antigravity")
			const script = "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$0.args\"\n"
			require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
			synctest.Test(t, func(t *testing.T) {
				var calls int
				started := time.Now()
				reports := append([]usage{tc.initial}, tc.recheck...)
				command := New(Dependencies{
					Interactive: func(io.Reader) bool { return true },
					Read: func(_ context.Context, fresh bool) (quotas.Snapshot, error) {
						require.True(t, fresh)
						require.Less(t, calls, len(reports))
						if calls > 0 {
							assert.LessOrEqual(t, time.Since(started), 5*time.Minute)
						}
						current := reports[calls]
						calls++
						return quotas.Snapshot{Reports: []quotas.Report{
							{ID: "openai-codex", OK: true, Limits: []quotas.Limit{
								{Label: "5 hours", Window: 5 * time.Hour},
							}},
							{ID: current.id, OK: true, Limits: []quotas.Limit{
								{Label: "5 hours", Window: 5 * time.Hour, Percent: current.percent},
							}},
						}}, nil
					},
					RunTUI: func(ctx context.Context, _ io.Reader, _ io.Writer, read quotas.Reader, warm quotas.Warmer, _ ...string) error {
						snapshot, err := read(ctx, true)
						if err != nil {
							return err
						}
						return warm(ctx, snapshot)
					},
				})
				command.SetIn(&bytes.Buffer{})
				command.SetOut(&bytes.Buffer{})
				command.SetErr(&bytes.Buffer{})
				command.SetArgs([]string{"--tui"})
				require.NoError(t, command.ExecuteContext(t.Context()))
				assert.Equal(t, len(reports), calls)
			})
			path := agent + ".args"
			if tc.want == "" {
				assert.NoFileExists(t, path)
				return
			}
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

func quotasOutput(t *testing.T, read quotas.Reader, args ...string) string {
	t.Helper()
	command := New(Dependencies{
		Read:  read,
		Now:   func() time.Time { return time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC) },
		Width: func(io.Writer) int { return 40 },
	})
	command.SetIn(&bytes.Buffer{})
	command.SetErr(&bytes.Buffer{})
	var stdout bytes.Buffer
	command.SetOut(&stdout)
	command.SetArgs(args)
	require.NoError(t, command.ExecuteContext(t.Context()))
	return ansi.Strip(stdout.String())
}
