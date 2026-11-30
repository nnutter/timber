package quotas

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
)

const (
	// defaultPoll is the wait between reads until a key chooses another.
	defaultPoll = 5 * time.Minute
	// ageEvery moves the reset clocks without asking the services again.
	ageEvery = 30 * time.Second

	screenWidth  = 80
	screenHeight = 40
)

// pollChoice is one key on the quota screen and the wait it selects.
type pollChoice struct {
	key      string
	label    string
	interval time.Duration
}

// polls are the waits the screen offers, in the order the footer shows them.
var polls = []pollChoice{
	{key: "1", label: "1m", interval: time.Minute},
	{key: "5", label: "5m", interval: 5 * time.Minute},
	{key: "0", label: "10m", interval: 10 * time.Minute},
}

// Reader loads one snapshot.
// fresh asks the services again, still no more often than their minimum gap.
type Reader func(context.Context, bool) (Snapshot, error)

// Run keeps the report on screen until the user quits.
// It reads again every five minutes, or every one or ten when that key is
// chosen, and moves the clocks in between, because the plan to spend changes
// as a window runs down. The wheel and a touch drag scroll the report; the
// program has to ask for those events or the terminal keeps them.
func Run(ctx context.Context, input io.Reader, output io.Writer, read Reader, warm Warmer, resumeArgs ...string) error {
	if read == nil {
		read = NewCollector().Reports
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	var pendingWarm sync.WaitGroup
	defer func() {
		cancel()
		// Bubble Tea does not wait for commands to finish on shutdown.
		pendingWarm.Wait()
	}()
	model := newScreen(func(fresh bool) (Snapshot, error) {
		return read(ctx, fresh)
	})
	model.resume = slices.Clone(resumeArgs)
	if warm != nil {
		model.warm = func(snapshot Snapshot) tea.Cmd {
			done := make(chan error, 1)
			pendingWarm.Go(func() { done <- warm(ctx, snapshot) })
			return func() tea.Msg { return warmedMsg{err: <-done} }
		}
	}
	options := []tea.ProgramOption{tea.WithContext(ctx)}
	if input != nil {
		options = append(options, tea.WithInput(input))
	}
	if output != nil {
		options = append(options, tea.WithOutput(output))
	}
	_, err := tea.NewProgram(model, options...).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("quotas: %w", err)
	}
	return nil
}

type screen struct {
	read     func(bool) (Snapshot, error)
	warm     func(Snapshot) tea.Cmd
	now      time.Time
	width    int
	height   int
	view     viewport.Model
	dragY    int
	dragging bool
	snapshot Snapshot
	ready    bool
	reading  bool
	problem  string
	warming  bool
	warmErr  error
	interval time.Duration
	// pollID is the timer the screen is waiting on. An older timer is ignored.
	pollID   int
	resume   []string
	quitting bool
}

func newScreen(read func(bool) (Snapshot, error)) *screen {
	return new(screen{
		read:     read,
		now:      time.Now().UTC(),
		width:    screenWidth,
		height:   screenHeight,
		view:     viewport.New(viewport.WithWidth(screenWidth), viewport.WithHeight(contentHeight(screenHeight))),
		reading:  true,
		interval: defaultPoll,
	})
}

func (s *screen) Init() tea.Cmd {
	return tea.Batch(s.fetch(true), scheduleAge())
}

func (s *screen) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.KeyPressMsg:
		return s.onKey(message)
	case tea.WindowSizeMsg:
		s.resize(message)
		return s, nil
	case tea.MouseMsg:
		return s.onMouse(message)
	case ageMsg:
		s.now = time.Time(message)
		s.sync()
		return s, scheduleAge()
	case refreshMsg:
		if message.id != s.pollID {
			return s, nil
		}
		return s.refresh()
	case fetchedMsg:
		return s.took(message)
	case warmedMsg:
		s.warming = false
		s.warmErr = message.err
		return s, nil
	}
	return s, nil
}

func (s *screen) View() tea.View {
	s.sync()
	var out strings.Builder
	out.WriteString(s.view.View())
	out.WriteString("\n")
	out.WriteString(s.footer())
	view := tea.NewView(out.String())
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	view.ProgramResume = s.programResume()
	return view
}

// armPoll waits, then reads again. A newer call retires the previous wait.
func (s *screen) armPoll(after time.Duration) tea.Cmd {
	s.pollID++
	id := s.pollID
	return tea.Tick(after, func(time.Time) tea.Msg {
		return refreshMsg{id: id}
	})
}

func (s *screen) body() string {
	var out strings.Builder
	switch {
	case s.ready:
		out.WriteString(Render(s.snapshot, s.now, s.width))
		out.WriteString(ageLine(s.snapshot, s.now))
		if s.problem != "" {
			out.WriteString("\n\n")
			out.WriteString(mutedStyle.Render(s.problem))
		}
		if s.warmErr != nil {
			out.WriteString("\n\n")
			out.WriteString(mutedStyle.Render(s.warmErr.Error()))
		}
	case s.problem != "":
		out.WriteString(mutedStyle.Render(s.problem))
	default:
		out.WriteString("Reading usage…")
	}
	return out.String()
}

func (s *screen) cannotWarm() bool {
	if s.warm == nil {
		return true
	}
	return s.warming
}

func (s *screen) choosePoll(interval time.Duration) (tea.Model, tea.Cmd) {
	if s.interval == interval {
		return s, nil
	}
	s.interval = interval
	if s.reading {
		return s, nil
	}
	return s, s.armPoll(s.interval)
}

func (s *screen) drag(message tea.MouseMsg) {
	switch message := message.(type) {
	case tea.MouseClickMsg:
		if message.Button == tea.MouseLeft {
			s.dragging = true
			s.dragY = message.Y
		}
	case tea.MouseReleaseMsg:
		s.dragging = false
	case tea.MouseMotionMsg:
		if !s.dragging {
			return
		}
		delta := s.dragY - message.Y
		s.dragY = message.Y
		s.scrollBy(delta)
	}
}

func (s *screen) fetch(fresh bool) tea.Cmd {
	read := s.read
	return func() tea.Msg {
		if read == nil {
			return fetchedMsg{err: errors.New("no usage reader"), at: time.Now()}
		}
		snapshot, err := read(fresh)
		return fetchedMsg{snapshot: snapshot, err: err, at: time.Now()}
	}
}

func (s *screen) footer() string {
	var out strings.Builder
	out.WriteString(mutedStyle.Render("r refresh"))
	for _, choice := range polls {
		out.WriteString(mutedStyle.Render(" · "))
		out.WriteString(s.pollLabel(choice))
	}
	out.WriteString(mutedStyle.Render(" · q quit"))
	return out.String()
}

func (s *screen) onKey(message tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch message.String() {
	case "q", "ctrl+c", "esc":
		s.quitting = true
		return s, tea.Quit
	case "r":
		return s.refresh()
	}
	interval, chosen := pollInterval(message.String())
	if chosen {
		return s.choosePoll(interval)
	}
	var command tea.Cmd
	s.view, command = s.view.Update(message)
	return s, command
}

func (s *screen) onMouse(message tea.MouseMsg) (tea.Model, tea.Cmd) {
	s.drag(message)
	var command tea.Cmd
	s.view, command = s.view.Update(message)
	return s, command
}

func (s *screen) pollLabel(choice pollChoice) string {
	label := choice.key + " " + choice.label
	if choice.interval == s.interval {
		return "[" + label + "]"
	}
	return mutedStyle.Render(label)
}

func (s *screen) programResume() *tea.ProgramResume {
	if s.quitting {
		return nil
	}
	if len(s.resume) == 0 {
		return nil
	}
	return new(tea.ProgramResume{Args: slices.Clone(s.resume)})
}

func (s *screen) refresh() (tea.Model, tea.Cmd) {
	if s.reading {
		return s, nil
	}
	s.reading = true
	return s, s.fetch(true)
}

func (s *screen) resize(message tea.WindowSizeMsg) {
	if message.Width >= minWidth {
		s.width = message.Width
	}
	if message.Height > 1 {
		s.height = message.Height
	}
	s.sync()
}

func (s *screen) scrollBy(delta int) {
	if delta > 0 {
		s.view.ScrollDown(delta)
		return
	}
	if delta < 0 {
		s.view.ScrollUp(-delta)
	}
}

func (s *screen) sync() {
	s.view.SetWidth(max(s.width, 1))
	s.view.SetHeight(contentHeight(s.height))
	s.view.SetContent(s.body())
}

func (s *screen) took(message fetchedMsg) (tea.Model, tea.Cmd) {
	s.reading = false
	s.now = message.at
	if message.err != nil {
		s.problem = message.err.Error()
	} else {
		s.snapshot = message.snapshot
		s.ready = true
		s.problem = ""
	}
	s.sync()
	poll := s.armPoll(s.interval)
	if message.err != nil || s.cannotWarm() {
		return s, poll
	}
	s.warming = true
	return s, tea.Batch(poll, s.warm(message.snapshot))
}

func contentHeight(height int) int {
	if height <= 1 {
		return 1
	}
	return height - 1
}

func ageLine(snapshot Snapshot, now time.Time) string {
	if len(Ordered(snapshot.Reports, now)) == 0 {
		return ""
	}
	age := Age(snapshot.FetchedAt, now)
	if age == "" {
		return ""
	}
	return "\n\n" + mutedStyle.Render(age)
}

func scheduleAge() tea.Cmd {
	return tea.Tick(ageEvery, func(at time.Time) tea.Msg {
		return ageMsg(at)
	})
}

func pollInterval(key string) (time.Duration, bool) {
	for _, choice := range polls {
		if choice.key == key {
			return choice.interval, true
		}
	}
	return 0, false
}

type ageMsg time.Time

type warmedMsg struct{ err error }

type refreshMsg struct {
	id int
}

type fetchedMsg struct {
	snapshot Snapshot
	err      error
	at       time.Time
}
