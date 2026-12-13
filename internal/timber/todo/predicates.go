package todo

// isSame reports whether a and b are equal.
func isSame[T comparable](a, b T) bool {
	return a == b
}

// isOpenEntry reports whether entry is an incomplete checklist item.
func isOpenEntry(entry Entry) bool {
	return !entry.Complete
}

// isOpenLine reports whether line is an incomplete checklist item.
func isOpenLine(line pruneLine) bool {
	return line.checkbox && isOpenEntry(line.entry)
}

// isCompletedLine reports whether line is a completed checklist item.
func isCompletedLine(line pruneLine) bool {
	return line.checkbox && !isOpenEntry(line.entry)
}

// isBlankLine reports whether line has no content.
func isBlankLine(line pruneLine) bool {
	return line.blank
}

// isInSubtree reports whether line nests under the item on parent.
func isInSubtree(line, parent pruneLine) bool {
	return line.blank || isDeeper(line, parent)
}

// isDeeper reports whether line is indented past parent.
func isDeeper(line, parent pruneLine) bool {
	return line.indent > parent.indent
}
