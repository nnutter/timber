package list

// isFalse reports whether v is false.
func isFalse(v bool) bool {
	return !v
}

// needsDetails reports whether the output needs each registration's alias,
// origin, and TODO progress. Quiet names sorted by name need none of them.
func needsDetails(quiet, sortName, asJSON bool) bool {
	return asJSON || isFalse(quiet) || isFalse(sortName)
}
