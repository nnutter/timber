package quotas

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const (
	maxWarmDelay = 5 * time.Minute
	warmPrompt   = "Reply OK."

	googleWarmModel = "gemini-4-hydrogen-low"
	codexWarmModel  = "gpt-6-luna"
)

// Warmer checks a snapshot and prompts providers whose five-hour windows remain unused.
type Warmer func(context.Context, Snapshot) error

type warmTarget struct {
	serviceID string
	unused    func(Snapshot) []string
	warm      func(context.Context) error
}

type pendingWarm struct {
	target warmTarget
	ids    []string
}

var warmTargets = []warmTarget{
	{
		serviceID: googleID,
		unused:    unusedGoogleWindows,
		warm: func(ctx context.Context) error {
			if err := exec.CommandContext(ctx, "antigravity", "--model", googleWarmModel, "--prompt", warmPrompt).Run(); err != nil {
				return fmt.Errorf("warm antigravity: %w", err)
			}
			return nil
		},
	},
	{
		serviceID: codexID,
		unused:    unusedCodexWindows,
		warm: func(ctx context.Context) error {
			err := exec.CommandContext(ctx, "codex",
				"exec",
				"--ephemeral",
				"--skip-git-repo-check",
				"-m", codexWarmModel,
				"-c", "model_reasoning_effort=low",
				"-c", "model_verbosity=low",
				"-c", "model_reasoning_summary=none",
				"-c", "service_tier=default",
				warmPrompt,
			).Run()
			if err != nil {
				return fmt.Errorf("warm codex: %w", err)
			}
			return nil
		},
	},
}

// NewWarmer uses recheck to confirm zero usage after a random wait of up to five minutes.
func NewWarmer(recheck func(context.Context, ...string) (Snapshot, error)) Warmer {
	return func(ctx context.Context, snapshot Snapshot) error {
		pending := pendingWarms(snapshot)
		if len(pending) == 0 {
			return nil
		}

		if err := waitWarmDelay(ctx); err != nil {
			return err
		}

		confirmed, err := recheck(ctx, warmServiceIDs(pending)...)
		if err != nil {
			return fmt.Errorf("recheck quotas before warming: %w", err)
		}

		var errs []error
		for _, item := range pending {
			stillUnused := slices.ContainsFunc(item.target.unused(confirmed), func(id string) bool {
				return slices.Contains(item.ids, id)
			})
			if !stillUnused {
				continue
			}
			if err := item.target.warm(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
}

func pendingWarms(snapshot Snapshot) []pendingWarm {
	var pending []pendingWarm
	for _, target := range warmTargets {
		if ids := target.unused(snapshot); len(ids) > 0 {
			pending = append(pending, pendingWarm{target: target, ids: ids})
		}
	}
	return pending
}

func warmServiceIDs(pending []pendingWarm) []string {
	ids := make([]string, 0, len(pending))
	for _, item := range pending {
		ids = append(ids, item.target.serviceID)
	}
	return ids
}

func waitWarmDelay(ctx context.Context) error {
	delay, err := rand.Int(rand.Reader, big.NewInt(int64(maxWarmDelay)))
	if err != nil {
		return fmt.Errorf("choose quota warming delay: %w", err)
	}
	timer := time.NewTimer(time.Duration(delay.Int64()))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func unusedGoogleWindows(snapshot Snapshot) []string {
	var ids []string
	for _, report := range snapshot.Reports {
		if !report.OK || !isGoogleReport(report.ID) {
			continue
		}
		if slices.ContainsFunc(report.Limits, unusedSessionLimit) {
			ids = append(ids, report.ID)
		}
	}
	return ids
}

func unusedCodexWindows(snapshot Snapshot) []string {
	var ids []string
	for _, report := range snapshot.Reports {
		if !report.OK || !isCodexReport(report.ID) {
			continue
		}
		if slices.ContainsFunc(report.Limits, unusedPrimarySessionLimit) {
			ids = append(ids, report.ID)
		}
	}
	return ids
}

func unusedPrimarySessionLimit(limit Limit) bool {
	return unusedSessionLimit(limit) && !strings.Contains(limit.Label, ", ")
}

func unusedSessionLimit(limit Limit) bool {
	if limit.Window != sessionWindow {
		return false
	}
	return limit.Percent == 0
}

func isGoogleReport(id string) bool {
	return id == googleID || strings.HasPrefix(id, googleID+"-")
}

func isCodexReport(id string) bool {
	return id == codexID
}
