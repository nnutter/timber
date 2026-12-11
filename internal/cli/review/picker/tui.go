package picker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nnutter/timber/internal/cli/review/display"
	"github.com/nnutter/timber/internal/timber/review"
)

var (
	titleStyle    = lipgloss.NewStyle().Bold(true)
	headerStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	selectedStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	mutedStyle    = lipgloss.NewStyle().Faint(true)
)

const (
	defaultWidth  = 80
	defaultHeight = 24
	// fixedLines are the title, blank line, and footer around the rows,
	// plus one blank line before the footer.
	fixedLines = 4
)

// RunPicker runs the terminal picker over result until the user chooses
// an action. It returns the selected entry for ActionReview.
func RunPicker(ctx context.Context, input io.Reader, output io.Writer, result review.Result) (review.Entry, Action, error) {
	initial := newModel(result)
	options := []tea.ProgramOption{tea.WithContext(ctx)}
	if reader := unwrapReader(input); reader != nil {
		options = append(options, tea.WithInput(reader))
	}
	if writer := unwrapWriter(output); writer != nil {
		options = append(options, tea.WithOutput(writer))
	}
	final, err := tea.NewProgram(initial, options...).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return review.Entry{}, ActionQuit, nil
	}
	if err != nil {
		return review.Entry{}, ActionQuit, fmt.Errorf("review picker: %w", err)
	}
	picked, ok := final.(*model)
	if !ok {
		return review.Entry{}, ActionQuit, errors.New("review picker returned unexpected model")
	}
	return picked.selected, picked.action, nil
}

type model struct {
	result   review.Result
	cursor   int
	offset   int
	width    int
	height   int
	selected review.Entry
	action   Action
}

func (m *model) Init() tea.Cmd {
	return nil
}

func (m *model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		if message.Width > 0 {
			m.width = message.Width
		}
		if message.Height > 0 {
			m.height = message.Height
		}
		m.ensureVisible()
		return m, nil
	case tea.KeyPressMsg:
		return m.onKey(message)
	}
	return m, nil
}

func (m *model) View() tea.View {
	m.ensureVisible()
	var out strings.Builder
	out.WriteString(titleStyle.Render(m.title()))
	out.WriteString("\n\n")
	if len(m.result.Entries) == 0 {
		out.WriteString("No stacks to review.\n")
	} else {
		statusWidth, commitsWidth := columnWidths(m.result.Entries)
		out.WriteString(headerStyle.Render(row("STATUS", "COMMITS (inclusive)", "", statusWidth, commitsWidth, m.subjectWidth(statusWidth, commitsWidth))))
		out.WriteString("\n")
		end := min(m.offset+m.visibleRows(), len(m.result.Entries))
		for i := m.offset; i < end; i++ {
			entry := m.result.Entries[i]
			marker := "  "
			// The subject goes last so truncation only cuts it.
			text := row(entryLabel(entry), display.ShortStack(entry.Stack), safeText(entry.Stack.Subject), statusWidth, commitsWidth, m.subjectWidth(statusWidth, commitsWidth))
			if i == m.cursor {
				marker = "› "
				text = selectedStyle.Render(text)
			}
			out.WriteString(marker + text + "\n")
		}
	}
	for _, attempt := range m.result.Active {
		fmt.Fprintf(&out, "Active attempt: %s  %s\n", safeText(attempt.ID), display.ShortStack(attempt.Stack))
	}
	out.WriteString("\n")
	out.WriteString(mutedStyle.Render("↑/↓ choose · enter review · r refresh · q quit"))
	view := tea.NewView(out.String())
	view.AltScreen = true
	return view
}

func (m *model) ensureVisible() {
	visible := m.visibleRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+visible {
		m.offset = m.cursor - visible + 1
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

func (m *model) move(delta int) {
	if len(m.result.Entries) == 0 {
		return
	}
	m.cursor = min(max(m.cursor+delta, 0), len(m.result.Entries)-1)
	m.ensureVisible()
}

func (m *model) onKey(message tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch message.String() {
	case "ctrl+c", "esc", "q":
		m.action = ActionQuit
		return m, tea.Quit
	case "enter":
		if len(m.result.Entries) == 0 {
			return m, nil
		}
		m.selected = m.result.Entries[m.cursor]
		m.action = ActionReview
		return m, tea.Quit
	case "r":
		m.action = ActionRefresh
		return m, tea.Quit
	default:
		m.onMoveKey(message.String())
	}
	return m, nil
}

func (m *model) onMoveKey(key string) {
	switch key {
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-m.visibleRows())
	case "pgdown":
		m.move(m.visibleRows())
	case "home":
		m.cursor = 0
		m.ensureVisible()
	case "end":
		if len(m.result.Entries) > 0 {
			m.cursor = len(m.result.Entries) - 1
		}
		m.ensureVisible()
	}
}

// subjectWidth is the room left for the subject after the marker and
// the status and commits columns. It is at least 1.
func (m *model) subjectWidth(statusWidth, commitsWidth int) int {
	// marker (2) + status + gap (2) + commits + gap (2)
	return max(m.width-(statusWidth+commitsWidth+6), 1)
}

func (m *model) title() string {
	branch := safeText(m.result.View.Branch)
	target := safeText(m.result.View.Target)
	switch {
	case branch != "" && isNonEmpty(target):
		return "Timber review: " + branch + " (" + target + ")"
	case branch != "":
		return "Timber review: " + branch
	default:
		return "Timber review"
	}
}

// visibleRows is the number of stack rows that fit between the title
// and the footer, including any active-attempt lines.
func (m *model) visibleRows() int {
	reserved := fixedLines + len(m.result.Active)
	if len(m.result.Entries) == 0 {
		reserved++
	}
	return max(m.height-reserved, 1)
}

func newModel(result review.Result) *model {
	return &model{
		result: result,
		cursor: initialCursor(result.Entries),
		width:  defaultWidth,
		height: defaultHeight,
	}
}

// initialCursor starts on the first stack that still needs review.
// Approved stacks keep their rows below it. When every stack is
// approved, the cursor stays on the first row.
func initialCursor(entries []review.Entry) int {
	for i, entry := range entries {
		if entry.Status != "approved" {
			return i
		}
	}
	return 0
}

func columnWidths(entries []review.Entry) (statusWidth, commitsWidth int) {
	statusWidth = len("STATUS")
	commitsWidth = len("COMMITS (inclusive)")
	for _, entry := range entries {
		statusWidth = max(statusWidth, len(entryLabel(entry)))
		commitsWidth = max(commitsWidth, len(display.ShortStack(entry.Stack)))
	}
	return statusWidth, commitsWidth
}

func entryLabel(entry review.Entry) string {
	label := display.EntryStatusLabel(entry)
	if entry.Previous != nil && isNeedsReview(entry.Status) {
		label += " (changed)"
	}
	return label
}

func row(status, commits, subject string, statusWidth, commitsWidth, subjectWidth int) string {
	return pad(status, statusWidth) + "  " + pad(commits, commitsWidth) + "  " + ansi.Truncate(subject, subjectWidth, "…")
}

func pad(text string, width int) string {
	if len(text) >= width {
		return text
	}
	return text + strings.Repeat(" ", width-len(text))
}

func safeText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(value))
}
