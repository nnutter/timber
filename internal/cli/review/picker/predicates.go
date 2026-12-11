package picker

// isNonEmpty reports whether value holds any text.
func isNonEmpty(value string) bool {
	return value != ""
}

// isNeedsReview reports whether status is the needs-review state.
func isNeedsReview(status string) bool {
	return status == "needs_review"
}
