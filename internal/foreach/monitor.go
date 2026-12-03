package foreach

import (
	"context"
	"errors"
	"fmt"
	"io"
	"syscall"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nnutter/timber/internal/display"
	"github.com/nnutter/timber/internal/process"
	"github.com/nnutter/timber/internal/terminal"
	"github.com/nnutter/timber/internal/timber"
)

const pollInterval = time.Second

// Run launches a dedicated Rex session and monitors it until all jobs exit or
// the user detaches. The session stays open so job output remains available.
func Run(ctx context.Context, command Command, name string, members []timber.WorktreeRef, arguments []string, input io.Reader, output io.Writer) error {
	run, err := startRex(ctx, command, name, members, arguments)
	if err != nil {
		return err
	}
	if sig, ok := process.InterruptSignal(ctx); ok {
		return run.forwardInterrupt(ctx, run.jobs, sig)
	}
	jobs, detached, watchErr := watch(ctx, run, input, output)
	if sig, ok := process.InterruptSignal(ctx); ok {
		return run.forwardInterrupt(ctx, jobs, sig)
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if watchErr != nil {
		return fmt.Errorf("monitor Rex session: %w", watchErr)
	}
	if detached {
		_, err := fmt.Fprintln(output, "Detached from Rex session")
		return err
	}
	_, err = fmt.Fprintln(output, renderJobs(jobs))
	return errors.Join(jobFailures(jobs), err)
}

func watch(ctx context.Context, run rexRun, input io.Reader, output io.Writer) ([]job, bool, error) {
	if !pending(run.jobs) || !terminal.IsInteractive(input) {
		return watchText(ctx, run), false, nil
	}
	screen := new(monitor{
		run:   run,
		ctx:   ctx,
		jobs:  run.jobs,
		table: viewport.New(viewport.WithWidth(80), viewport.WithHeight(20)),
	})
	model, err := tea.NewProgram(screen, tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithInput(input), tea.WithOutput(output)).Run()
	if final, ok := model.(*monitor); ok {
		return final.jobs, final.detached, err
	}
	return run.jobs, false, err
}

func watchText(ctx context.Context, run rexRun) []job {
	jobs := run.jobs
	for pending(jobs) {
		jobs = run.refresh(ctx, jobs)
		if !pending(jobs) {
			break
		}
		select {
		case <-ctx.Done():
			return jobs
		case <-time.After(pollInterval):
		}
	}
	return jobs
}

type monitor struct {
	run       rexRun
	ctx       context.Context
	jobs      []job
	table     viewport.Model
	signalErr error
	detached  bool
}

type (
	jobsMessage   []job
	signalMessage struct{ err error }
)

func (m *monitor) Init() tea.Cmd {
	return m.refresh()
}

func (m *monitor) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.KeyPressMsg:
		switch message.String() {
		case "q", "esc":
			m.detached = true
			return m, tea.Quit
		case "ctrl+c":
			return m, m.send(syscall.SIGINT)
		case "t":
			return m, m.send(syscall.SIGTERM)
		}
	case tea.WindowSizeMsg:
		m.table.SetWidth(message.Width)
		m.table.SetHeight(max(1, message.Height-4))
	case jobsMessage:
		m.jobs = message
		if !pending(m.jobs) {
			return m, tea.Quit
		}
		return m, tea.Tick(pollInterval, func(time.Time) tea.Msg { return refreshMessage{} })
	case refreshMessage:
		return m, m.refresh()
	case signalMessage:
		m.signalErr = message.err
		return m, nil
	}
	var command tea.Cmd
	m.table, command = m.table.Update(message)
	return m, command
}

func (m *monitor) View() tea.View {
	m.table.SetContent(renderJobs(m.jobs))
	footer := "q/esc detach   ctrl+c interrupt   t terminate"
	if m.signalErr != nil {
		footer += "\n" + display.WarningStyle.Render(ansi.Strip(m.signalErr.Error()))
	}
	view := tea.NewView("Rex session\n\n" + m.table.View() + "\n" + footer)
	view.AltScreen = true
	return view
}

func (m *monitor) refresh() tea.Cmd {
	jobs := m.jobs
	return func() tea.Msg { return jobsMessage(m.run.refresh(m.ctx, jobs)) }
}

func (m *monitor) send(sig syscall.Signal) tea.Cmd {
	jobs := m.jobs
	return func() tea.Msg {
		return signalMessage{err: m.run.signal(m.ctx, jobs, sig)}
	}
}

type refreshMessage struct{}

func renderJobs(jobs []job) string {
	table := display.NewOutputTable("Repo", "Status", "Error Details").BorderRow(true)
	for _, item := range jobs {
		status, detail := "working", "none"
		if item.err != nil {
			status, detail = display.WarningStyle.Render("error"), ansi.Strip(item.err.Error())
		} else if item.done {
			status = display.StatusStyle.Render("done")
		}
		table.Row(item.repo, status, detail)
	}
	return table.String()
}

func pending(jobs []job) bool {
	for _, item := range jobs {
		if !item.done {
			return true
		}
	}
	return false
}

func jobFailures(jobs []job) error {
	var failures int
	for _, item := range jobs {
		if item.err != nil {
			failures++
		}
	}
	if failures == 0 {
		return nil
	}
	return fmt.Errorf("%d of %d batch jobs failed", failures, len(jobs))
}
