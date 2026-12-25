package quotas_test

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

	cliquotas "github.com/nnutter/timber/internal/cli/quotas"
	"github.com/nnutter/timber/internal/quotas"
)

func TestQuotasPrintsThePlanToSpendFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var fresh bool
	command := cliquotas.New(cliquotas.Dependencies{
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
	command := cliquotas.New(cliquotas.Dependencies{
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
	command := cliquotas.New(cliquotas.Dependencies{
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
	command := cliquotas.New(cliquotas.Dependencies{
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
	command := cliquotas.New(cliquotas.Dependencies{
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
	command := cliquotas.New(cliquotas.Dependencies{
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
	command := cliquotas.New(cliquotas.Dependencies{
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
	command := cliquotas.New(cliquotas.Dependencies{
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
		{name: "warm", args: []string{"--tui", "--warm"}, wantTail: []string{"quotas", "--tui", "--warm"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var gotResume []string
			command := cliquotas.New(cliquotas.Dependencies{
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

func TestQuotasDoesNotWarmWithoutWarm(t *testing.T) {
	type testCase struct {
		name string
		args []string
	}
	for _, tc := range []testCase{
		{name: "default"},
		{name: "json", args: []string{"--json"}},
		{name: "tui", args: []string{"--tui"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			agent := filepath.Join(dir, "antigravity")
			const script = "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$0.args\"\n"
			require.NoError(t, os.WriteFile(agent, []byte(script), 0o700))
			synctest.Test(t, func(t *testing.T) {
				var calls int
				command := cliquotas.New(cliquotas.Dependencies{
					Interactive: func(io.Reader) bool { return true },
					Read: func(context.Context, bool) (quotas.Snapshot, error) {
						calls++
						return quotas.Snapshot{Reports: []quotas.Report{
							{ID: "google-ai-gemini-models", OK: true, Limits: []quotas.Limit{
								{Label: "5 hours", Window: 5 * time.Hour},
							}},
						}}, nil
					},
					RunTUI: func(ctx context.Context, _ io.Reader, _ io.Writer, read quotas.Reader, warm quotas.Warmer, _ ...string) error {
						snapshot, err := read(ctx, true)
						if err != nil {
							return err
						}
						if warm == nil {
							return nil
						}
						return warm(ctx, snapshot)
					},
				})
				command.SetIn(&bytes.Buffer{})
				command.SetOut(&bytes.Buffer{})
				command.SetErr(&bytes.Buffer{})
				command.SetArgs(tc.args)

				require.NoError(t, command.ExecuteContext(t.Context()))
				assert.Equal(t, 1, calls)
			})
			assert.NoFileExists(t, agent+".args")
		})
	}
}

func TestQuotasWarmNeedsTUI(t *testing.T) {
	t.Parallel()
	command := cliquotas.New(cliquotas.Dependencies{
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
	command.SetArgs([]string{"--warm"})

	err := command.ExecuteContext(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "warm")
	assert.Contains(t, err.Error(), "tui")
}

func TestQuotasWarmsOnlyWhenAskedAndStillAtZero(t *testing.T) {
	type step struct {
		googleID      string
		googlePercent float64
		codexLimits   []quotas.Limit
	}
	type testCase struct {
		name            string
		initial         step
		recheck         []step
		wantAntigravity string
		wantCodex       string
	}
	googleGroup := "google-ai-gemini-models"
	usedCodex := []quotas.Limit{{Label: "5 hours", Window: 5 * time.Hour, Percent: 1}}
	unusedCodex := []quotas.Limit{{Label: "5 hours", Window: 5 * time.Hour}}
	const (
		warmGoogleArgs = "--model\ngemini-4-hydrogen-low\n--prompt\nReply OK.\n"
		warmCodexArgs  = "exec\n--ephemeral\n--skip-git-repo-check\n-m\ngpt-6-luna\n-c\nmodel_reasoning_effort=low\n-c\nmodel_verbosity=low\n-c\nmodel_reasoning_summary=none\n-c\nservice_tier=default\nReply OK.\n"
	)
	for _, tc := range []testCase{
		{
			name:            "Google AI window still unused",
			initial:         step{googleID: googleGroup, codexLimits: usedCodex},
			recheck:         []step{{googleID: googleGroup, codexLimits: usedCodex}},
			wantAntigravity: warmGoogleArgs,
		},
		{
			name:    "Google AI window used during wait",
			initial: step{googleID: googleGroup, codexLimits: usedCodex},
			recheck: []step{{googleID: googleGroup, googlePercent: 1, codexLimits: usedCodex}},
		},
		{
			name:    "original Google AI window missing",
			initial: step{googleID: googleGroup, codexLimits: usedCodex},
			recheck: []step{{googleID: "google-ai-another-group", codexLimits: usedCodex}},
		},
		{
			name:      "Codex window still unused",
			initial:   step{googleID: googleGroup, googlePercent: 1, codexLimits: unusedCodex},
			recheck:   []step{{googleID: googleGroup, googlePercent: 1, codexLimits: unusedCodex}},
			wantCodex: warmCodexArgs,
		},
		{
			name:    "Codex window used during wait",
			initial: step{googleID: googleGroup, googlePercent: 1, codexLimits: unusedCodex},
			recheck: []step{{googleID: googleGroup, googlePercent: 1, codexLimits: usedCodex}},
		},
		{
			name: "only prefixed Codex model window unused",
			initial: step{
				googleID: googleGroup, googlePercent: 1,
				codexLimits: []quotas.Limit{
					{Label: "5 hours", Window: 5 * time.Hour, Percent: 1},
					{Label: "GPT-5.3-Codex-Spark, 5 hours", Window: 5 * time.Hour},
				},
			},
		},
		{
			name:            "Google AI and Codex windows both still unused",
			initial:         step{googleID: googleGroup, codexLimits: unusedCodex},
			recheck:         []step{{googleID: googleGroup, codexLimits: unusedCodex}},
			wantAntigravity: warmGoogleArgs,
			wantCodex:       warmCodexArgs,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			const script = "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$0.args\"\n"
			antigravity := filepath.Join(dir, "antigravity")
			codex := filepath.Join(dir, "codex")
			require.NoError(t, os.WriteFile(antigravity, []byte(script), 0o700))
			require.NoError(t, os.WriteFile(codex, []byte(script), 0o700))
			synctest.Test(t, func(t *testing.T) {
				var calls int
				started := time.Now()
				steps := append([]step{tc.initial}, tc.recheck...)
				command := cliquotas.New(cliquotas.Dependencies{
					Interactive: func(io.Reader) bool { return true },
					Read: func(_ context.Context, fresh bool) (quotas.Snapshot, error) {
						require.True(t, fresh)
						require.Less(t, calls, len(steps))
						if calls > 0 {
							assert.LessOrEqual(t, time.Since(started), 5*time.Minute)
						}
						current := steps[calls]
						calls++
						return quotas.Snapshot{Reports: []quotas.Report{
							{ID: "openai-codex", OK: true, Limits: current.codexLimits},
							{ID: current.googleID, OK: true, Limits: []quotas.Limit{
								{Label: "5 hours", Window: 5 * time.Hour, Percent: current.googlePercent},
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
				command.SetArgs([]string{"--tui", "--warm"})
				require.NoError(t, command.ExecuteContext(t.Context()))
				assert.Equal(t, len(steps), calls)
			})
			assertRecordedArgs(t, antigravity+".args", tc.wantAntigravity)
			assertRecordedArgs(t, codex+".args", tc.wantCodex)
		})
	}
}

func assertRecordedArgs(t *testing.T, path, want string) {
	t.Helper()
	if want == "" {
		assert.NoFileExists(t, path)
		return
	}
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, want, string(got))
}

func quotasOutput(t *testing.T, read quotas.Reader, args ...string) string {
	t.Helper()
	command := cliquotas.New(cliquotas.Dependencies{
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
