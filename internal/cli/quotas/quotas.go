// Package quotas exposes `timber quotas`.
package quotas

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/nnutter/timber/internal/quotas"
	"github.com/nnutter/timber/internal/terminal"
)

// Dependencies connects the quotas command to a usage read.
// Zero values read the signed-in services, the current time, and the terminal.
type Dependencies struct {
	Read        quotas.Reader
	Now         func() time.Time
	Width       func(io.Writer) int
	Interactive func(io.Reader) bool
	RunTUI      func(context.Context, io.Reader, io.Writer, quotas.Reader, quotas.Warmer, ...string) error
}

// New constructs the command that shows which subscription to use next.
func New(deps Dependencies) *cobra.Command {
	recheck := func(ctx context.Context, _ ...string) (quotas.Snapshot, error) {
		return deps.Read(ctx, true)
	}
	if deps.Read == nil {
		collector := quotas.NewCollector()
		deps.Read = collector.Reports
		recheck = collector.Recheck
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Width == nil {
		deps.Width = terminalWidth
	}
	if deps.Interactive == nil {
		deps.Interactive = terminal.IsInteractive
	}
	if deps.RunTUI == nil {
		deps.RunTUI = quotas.Run
	}
	var keep, asJSON, rolling, warm bool
	command := &cobra.Command{
		Use:   "quotas",
		Short: "Show AI subscription usage, soonest waste first",
		Long: `Show how full each signed-in AI subscription is.

The plan that would waste the most of its longest window comes first:
unused share divided by the share of that window still left. Spend that
subscription before its reset throws the remainder away. A plan with no
reset clock comes next, least used first. A balance with no limits comes
after those, and a plan that failed comes last.

The report prints once. --tui keeps it on screen and refreshes it
every 5 minutes while the windows run down. Keys 1, 5, and 0 choose
1, 5, and 10 minutes. --json prints the clocks, balances, and failures
once, for another program to draw. It cannot be combined with --tui.
--rolling includes OpenCode Go's 5-hour window, which the report
otherwise leaves out.

In --tui mode, --warm starts each provider's unused 5-hour window. If
Google AI's or ChatGPT's 5-hour usage is 0%, Timber waits up to 5
minutes at random and checks again. If the same window still shows 0%
used, Timber sends "Reply OK." to Antigravity or Codex with its
cheapest model and lowest reasoning effort.`,
		Args: cobra.NoArgs,
		RunE: run(deps, &keep, &asJSON, &rolling, &warm, quotas.NewWarmer(recheck)),
	}
	command.Flags().BoolVar(&keep, "tui", false, "Keep the report on screen and refresh it")
	command.Flags().BoolVar(&asJSON, "json", false, "Print the report as JSON")
	command.Flags().BoolVar(&rolling, "rolling", false, "Show OpenCode Go's 5-hour window")
	command.Flags().BoolVar(&warm, "warm", false, "Warm unused 5-hour windows in --tui")
	command.MarkFlagsMutuallyExclusive("tui", "json")
	return command
}

func run(deps Dependencies, keep, asJSON, rolling, enableWarm *bool, warmer quotas.Warmer) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, _ []string) error {
		if *enableWarm {
			if !*keep {
				return fmt.Errorf("quotas --warm needs --tui")
			}
		}
		read := deps.Read
		if !*rolling {
			read = hideOpenCodeRolling(read)
		}
		if *keep {
			if !deps.Interactive(command.InOrStdin()) {
				return fmt.Errorf("quotas --tui needs a terminal")
			}
			var warm quotas.Warmer
			if *enableWarm {
				warm = warmer
			}
			return deps.RunTUI(command.Context(), command.InOrStdin(), command.OutOrStdout(), read, warm, resumeArgs(*rolling, *enableWarm)...)
		}
		snapshot, err := read(command.Context(), true)
		if err != nil {
			return err
		}
		return printSnapshot(command, deps, snapshot, *asJSON)
	}
}

func printSnapshot(command *cobra.Command, deps Dependencies, snapshot quotas.Snapshot, asJSON bool) error {
	out := command.OutOrStdout()
	if asJSON {
		return printJSON(out, snapshot)
	}
	text := quotas.Render(snapshot, deps.Now(), deps.Width(out))
	_, err := fmt.Fprintln(colorprofile.NewWriter(out, os.Environ()), text)
	return err
}

func hideOpenCodeRolling(read quotas.Reader) quotas.Reader {
	return func(ctx context.Context, fresh bool) (quotas.Snapshot, error) {
		snapshot, err := read(ctx, fresh)
		if err != nil {
			return quotas.Snapshot{}, err
		}
		return quotas.OmitOpenCodeRolling(snapshot), nil
	}
}

func printJSON(output io.Writer, snapshot quotas.Snapshot) error {
	encoded, err := quotas.Encode(snapshot)
	if err != nil {
		return fmt.Errorf("encode quotas: %w", err)
	}
	_, err = fmt.Fprintln(output, string(encoded))
	return err
}

func terminalWidth(output io.Writer) int {
	file, ok := output.(*os.File)
	if !ok {
		return 80
	}
	width, _, err := term.GetSize(int(file.Fd()))
	if err != nil || narrow(width) {
		return 80
	}
	return width
}

func narrow(width int) bool { return width < 24 }

func resumeArgs(rolling, warm bool) []string {
	program, err := os.Executable()
	if err != nil || !filepath.IsAbs(program) {
		program = "timber"
	}
	args := []string{program, "quotas", "--tui"}
	if rolling {
		args = append(args, "--rolling")
	}
	if warm {
		args = append(args, "--warm")
	}
	return args
}
