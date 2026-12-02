package quotas

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const maxWarmDelay = 5 * time.Minute

// Warmer checks a snapshot and prompts Antigravity if its window remains unused.
type Warmer func(context.Context, Snapshot) error

// NewWarmer uses recheck to confirm zero usage after a random wait of up to five minutes.
func NewWarmer(recheck func(context.Context, ...string) (Snapshot, error)) Warmer {
	return func(ctx context.Context, snapshot Snapshot) error {
		unused := unusedGoogleWindows(snapshot)
		if len(unused) == 0 {
			return nil
		}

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
		}

		confirmed, err := recheck(ctx, googleID)
		if err != nil {
			return fmt.Errorf("recheck quotas before warming: %w", err)
		}
		stillUnused := slices.ContainsFunc(unusedGoogleWindows(confirmed), func(id string) bool {
			return slices.Contains(unused, id)
		})
		if !stillUnused {
			return nil
		}
		if err := exec.CommandContext(ctx, "antigravity", "--prompt", "are you there?").Run(); err != nil {
			return fmt.Errorf("warm antigravity: %w", err)
		}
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

func unusedSessionLimit(limit Limit) bool {
	if limit.Window != sessionWindow {
		return false
	}
	return limit.Percent == 0
}

func isGoogleReport(id string) bool {
	return id == googleID || strings.HasPrefix(id, googleID+"-")
}
