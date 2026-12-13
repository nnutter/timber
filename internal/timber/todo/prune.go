package todo

import "strings"

// PruneOutcome reports which completed items a prune removes and which
// completed items it keeps because an item nested under them is still open.
type PruneOutcome struct {
	Removed []Entry
	Kept    []Entry
}

// PruneCompleted returns contents without the completed checklist items that
// have no open descendant. A removed item takes the lines nested under it,
// which include notes and completed children. Blank lines between items stay,
// and every other line keeps its original text and line ending.
func PruneCompleted(contents string) (string, PruneOutcome) {
	lines := parsePruneLines(contents)
	var outcome PruneOutcome
	removed := make([]bool, len(lines))
	for index, line := range lines {
		if !isCompletedLine(line) {
			continue
		}
		if removed[index] {
			outcome.Removed = append(outcome.Removed, line.entry)
			continue
		}
		end := subtreeEnd(lines, index)
		if hasOpenDescendant(lines, index, end) {
			outcome.Kept = append(outcome.Kept, line.entry)
			continue
		}
		outcome.Removed = append(outcome.Removed, line.entry)
		for mark := index; mark < end; mark++ {
			removed[mark] = true
		}
	}
	if len(outcome.Removed) == 0 {
		return contents, outcome
	}
	var pruned strings.Builder
	pruned.Grow(len(contents))
	for index, line := range lines {
		if !removed[index] {
			pruned.WriteString(line.raw)
		}
	}
	return pruned.String(), outcome
}

// pruneLine is one line of TODO.md with the fields that decide nesting.
type pruneLine struct {
	raw      string
	blank    bool
	checkbox bool
	entry    Entry
	indent   int
}

// parsePruneLines splits contents into lines that keep their line endings and
// records the indentation and checkbox fields of each line.
func parsePruneLines(contents string) []pruneLine {
	var lines []pruneLine
	lineNumber := 0
	for len(contents) > 0 {
		raw := contents
		if next := strings.IndexByte(contents, '\n'); next >= 0 {
			raw = contents[:next+1]
		}
		contents = contents[len(raw):]
		lineNumber++
		text := strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
		line := pruneLine{raw: raw, blank: strings.TrimSpace(text) == "", indent: todoIndentWidth(text)}
		if checked, title, ok := todoItemChecked(strings.TrimSpace(text)); ok {
			line.checkbox = true
			line.entry = Entry{ID: lineNumber, Indent: line.indent, Title: title, Complete: checked}
		}
		lines = append(lines, line)
	}
	return lines
}

// subtreeEnd returns the index just past the lines nested under the item at
// index. Blank lines belong to the subtree only when a deeper line follows
// them, so separators between items stay in place.
func subtreeEnd(lines []pruneLine, index int) int {
	end := index + 1
	for end < len(lines) && isInSubtree(lines[end], lines[index]) {
		end++
	}
	for end > index+1 && isBlankLine(lines[end-1]) {
		end--
	}
	return end
}

// hasOpenDescendant reports whether any checkbox between start and end, which
// excludes the item itself, is incomplete.
func hasOpenDescendant(lines []pruneLine, start, end int) bool {
	for index := start + 1; index < end; index++ {
		if isOpenLine(lines[index]) {
			return true
		}
	}
	return false
}
