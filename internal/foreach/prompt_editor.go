package foreach

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
)

type promptMode struct {
	normal bool
	goTop  bool
}

func (m *promptMode) edit(editor *textarea.Model, key string) tea.Cmd {
	if key == "g" {
		if m.goTop {
			editor.MoveToBegin()
		}
		m.goTop = !m.goTop
		return nil
	}
	m.goTop = false
	switch key {
	case "i":
		m.normal = false
	case "a":
		m.normal = false
		return appendAtPrompt(editor)
	case "0":
		editor.CursorStart()
	case "$":
		editor.CursorEnd()
		return clampPromptCursor(editor)
	case "G":
		editor.MoveToEnd()
		editor.CursorStart()
	case "w", "b", "e":
		movePromptWord(editor, key)
	default:
		return editPromptCharacter(editor, key)
	}
	return nil
}

func (m *promptMode) escape(editor *textarea.Model) tea.Cmd {
	m.goTop = false
	if m.normal {
		return nil
	}
	m.normal = true
	if promptColumn(editor) > 0 {
		return promptKey(editor, tea.KeyLeft)
	}
	return nil
}

func appendAtPrompt(editor *textarea.Model) tea.Cmd {
	if promptColumn(editor) < promptLineLength(editor) {
		return promptKey(editor, tea.KeyRight)
	}
	return nil
}

func editPromptCharacter(editor *textarea.Model, key string) tea.Cmd {
	column, length := promptColumn(editor), promptLineLength(editor)
	switch key {
	case "h":
		if column > 0 {
			return promptKey(editor, tea.KeyLeft)
		}
	case "l":
		if column < length-1 {
			return promptKey(editor, tea.KeyRight)
		}
	case "j":
		movePromptLine(editor, editor.Line()+1, column)
	case "k":
		movePromptLine(editor, editor.Line()-1, column)
	case "x":
		if column < length {
			command := promptKey(editor, tea.KeyDelete)
			return tea.Batch(command, clampPromptCursor(editor))
		}
	}
	return nil
}

func clampPromptCursor(editor *textarea.Model) tea.Cmd {
	if promptLineLength(editor) == 0 {
		return nil
	}
	if promptColumn(editor) == promptLineLength(editor) {
		return promptKey(editor, tea.KeyLeft)
	}
	return nil
}

func movePromptLine(editor *textarea.Model, line, column int) {
	if line < 0 {
		return
	}
	if line >= editor.LineCount() {
		return
	}
	editor.MoveToBegin()
	for editor.Line() < line {
		editor.CursorEnd()
		_ = promptKey(editor, tea.KeyRight)
	}
	editor.SetCursorColumn(column)
	_ = clampPromptCursor(editor)
}

func movePromptWord(editor *textarea.Model, motion string) {
	value := editor.Value()
	lines := strings.Split(value, "\n")
	position := promptColumn(editor)
	for _, line := range lines[:editor.Line()] {
		position += 1 + utf8.RuneCountInString(line)
	}
	runes := []rune(value)
	if len(runes) == 0 {
		return
	}
	target := wordPosition(runes, position, motion)
	before := string(runes[:target])
	_, line, found := strings.CutLast(before, "\n")
	if !found {
		line = before
	}
	movePromptLine(editor, strings.Count(before, "\n"), utf8.RuneCountInString(line))
}

func promptColumn(editor *textarea.Model) int {
	line := editor.LineInfo()
	return line.StartColumn + line.ColumnOffset
}

func promptKey(editor *textarea.Model, code rune) tea.Cmd {
	next, command := editor.Update(tea.KeyPressMsg(tea.Key{Code: code}))
	*editor = next
	return command
}

func promptLineLength(editor *textarea.Model) int {
	return utf8.RuneCountInString(strings.Split(editor.Value(), "\n")[editor.Line()])
}

func wordPosition(runes []rune, current int, motion string) int {
	switch motion {
	case "b":
		index := max(0, current-1)
		for index > 0 && unicode.IsSpace(runes[index]) {
			index--
		}
		for index > 0 && sameWordClass(runes[index-1], runes[index]) {
			index--
		}
		return index
	case "e":
		index := skipWordClass(runes, current+1, ' ')
		if index >= len(runes) {
			return len(runes) - 1
		}
		return skipWordClass(runes, index, runes[index]) - 1
	default:
		if current >= len(runes) {
			return len(runes) - 1
		}
		index := skipWordClass(runes, current, runes[current])
		return min(len(runes)-1, skipWordClass(runes, index, ' '))
	}
}

func skipWordClass(runes []rune, index int, member rune) int {
	for index < len(runes) && sameWordClass(runes[index], member) {
		index++
	}
	return index
}

func sameWordClass(a, b rune) bool {
	return wordClass(a) == wordClass(b)
}

func wordClass(char rune) int {
	if unicode.IsSpace(char) {
		return 0
	}
	if char == '_' || unicode.IsLetter(char) || unicode.IsNumber(char) || unicode.IsMark(char) {
		return 1
	}
	return 2
}
