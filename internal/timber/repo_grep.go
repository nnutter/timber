package timber

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// originHeadReference is the tree searched by cross-repository grep. Passing
// the full reference keeps the output prefix unambiguous.
const originHeadReference = "refs/remotes/origin/HEAD"

// RepoGrepOptions selects the repositories, patterns, and git grep flags for
// one cross-repository search.
type RepoGrepOptions struct {
	// Repos names the repositories to search. An empty list searches every
	// registered repository.
	Repos []string
	// Patterns holds the git grep patterns. Repeated patterns match with OR.
	Patterns []string
	// Pathspecs restricts the search the way git grep pathspecs do.
	Pathspecs []string
	// IgnoreCase matches patterns without regard to case.
	IgnoreCase bool
	// ExtendedRegexp interprets patterns as extended regular expressions.
	ExtendedRegexp bool
	// FixedStrings interprets patterns as literal strings.
	FixedStrings bool
	// WordRegexp matches whole words only.
	WordRegexp bool
	// InvertMatch selects lines that do not match.
	InvertMatch bool
	// FilesWithMatches reports each file once instead of each matching line.
	FilesWithMatches bool
	// LineNumbers includes the line number in each match.
	LineNumbers bool
	// Fetch updates origin before searching.
	Fetch bool
}

// RepoGrepMatch is one selected line, or one file when FilesWithMatches is
// set. Line is zero and Text is empty for a file match.
type RepoGrepMatch struct {
	Repo string
	Path string
	Line int
	Text string
}

// RepoGrepReporters receives matches and repositories that were skipped.
type RepoGrepReporters struct {
	Match   func(RepoGrepMatch) error
	Warning func(error) error
}

// skipGrepRepository reports a repository that cannot be searched. An
// explicitly named repository fails; a repository found by searching all of
// them is skipped with a warning.
func skipGrepRepository(explicit bool, err error, warn func(error) error) error {
	if explicit {
		return err
	}
	return warn(err)
}

// fetchGrepOrigin refreshes the remote-tracking refs, including origin/HEAD
// when the Git version supports it. Older Git versions need set-head.
func fetchGrepOrigin(repository *Repository) error {
	hasOrigin, err := repository.hasOriginRemote()
	if err != nil {
		return err
	}
	if !hasOrigin {
		// A repository without a remote has no origin/HEAD either; the
		// caller reports that state.
		return nil
	}

	if _, err := repository.git("-c", "remote.origin.followRemoteHEAD=always", "fetch", remoteName); err != nil {
		return fmt.Errorf("fetch %s: %w", remoteName, err)
	}
	available, err := repositoryHasOriginHead(repository)
	if err != nil {
		return err
	}
	if available {
		return nil
	}
	if _, err := repository.git("remote", "set-head", remoteName, "--auto"); err != nil {
		return fmt.Errorf("resolve origin/HEAD: %w", err)
	}
	return nil
}

// repositoryHasOriginHead reports whether origin/HEAD resolves to a commit.
func repositoryHasOriginHead(repository *Repository) (bool, error) {
	_, err := repository.git("rev-parse", "--verify", "--quiet", originHeadReference+"^{commit}")
	if err == nil {
		return true, nil
	}
	if exitError, ok := errors.AsType[*exec.ExitError](err); ok && isSame(exitError.ExitCode(), 1) {
		return false, nil
	}
	return false, err
}

// repoGrepArgs builds the git grep invocation that searches one origin/HEAD
// tree. The -- separator keeps every supplied pathspec out of revision
// parsing.
func repoGrepArgs(repository *Repository, options RepoGrepOptions) []string {
	args := []string{"--git-dir", repository.GitDir, "grep", "-z", "-I"}
	switch {
	case options.FilesWithMatches:
		args = append(args, "-l")
	case options.LineNumbers:
		args = append(args, "-n")
	}
	for _, flag := range []struct {
		set  bool
		name string
	}{
		{options.IgnoreCase, "-i"},
		{options.ExtendedRegexp, "-E"},
		{options.FixedStrings, "-F"},
		{options.WordRegexp, "-w"},
		{options.InvertMatch, "-v"},
	} {
		if flag.set {
			args = append(args, flag.name)
		}
	}
	for _, pattern := range options.Patterns {
		args = append(args, "-e", pattern)
	}
	args = append(args, originHeadReference, "--")
	return append(args, options.Pathspecs...)
}

// repoGrepWriter parses the NUL-delimited fields and newline-terminated
// matches that git grep -z writes.
type repoGrepWriter struct {
	repo        string
	prefix      string
	lineNumbers bool
	filesOnly   bool
	report      func(RepoGrepMatch) error

	buffer []byte
	stage  int
	path   string
	line   int
	err    error
}

func (w *repoGrepWriter) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	w.buffer = append(w.buffer, data...)
	if err := w.drain(); err != nil {
		w.err = err
		return 0, err
	}
	return len(data), nil
}

func (w *repoGrepWriter) drain() error {
	for {
		complete, err := w.readStage()
		if err != nil {
			return err
		}
		if !complete {
			return nil
		}
	}
}

// finish rejects an incomplete final record. git grep ends every record it
// writes, so a remainder means the output was not what this parser expects.
func (w *repoGrepWriter) finish() error {
	if len(w.buffer) == 0 {
		return nil
	}
	return fmt.Errorf("grep repository %q: unexpected partial output", w.repo)
}

func (w *repoGrepWriter) handleLine(field []byte) error {
	line, err := strconv.Atoi(string(field))
	if err != nil {
		return fmt.Errorf("parse git grep line number: %w", err)
	}
	w.line = line
	w.stage = grepTextStage
	return nil
}

func (w *repoGrepWriter) handlePath(field []byte) error {
	path, found := strings.CutPrefix(string(field), w.prefix)
	if !found {
		return fmt.Errorf("unexpected git grep path %q", field)
	}
	w.path = path
	if w.filesOnly {
		return w.report(RepoGrepMatch{Repo: w.repo, Path: path})
	}
	if w.lineNumbers {
		w.stage = grepLineStage
	} else {
		w.stage = grepTextStage
	}
	return nil
}

func (w *repoGrepWriter) handleText(field []byte) error {
	if err := w.report(RepoGrepMatch{Repo: w.repo, Path: w.path, Line: w.line, Text: string(field)}); err != nil {
		return err
	}
	w.line = 0
	w.stage = grepPathStage
	return nil
}

// nextField returns the bytes before delimiter and removes them and the
// delimiter from the buffer.
func (w *repoGrepWriter) nextField(delimiter byte) ([]byte, bool) {
	index := bytes.IndexByte(w.buffer, delimiter)
	if index < 0 {
		return nil, false
	}
	field := w.buffer[:index]
	w.buffer = w.buffer[index+1:]
	return field, true
}

// readStage consumes one field. It reports false when the buffer does not
// hold a complete field yet.
func (w *repoGrepWriter) readStage() (bool, error) {
	switch w.stage {
	case grepPathStage:
		field, found := w.nextField(0)
		if !found {
			return false, nil
		}
		return true, w.handlePath(field)
	case grepLineStage:
		field, found := w.nextField(0)
		if !found {
			return false, nil
		}
		return true, w.handleLine(field)
	default:
		field, found := w.nextField('\n')
		if !found {
			return false, nil
		}
		return true, w.handleText(field)
	}
}

const (
	grepPathStage = iota
	grepLineStage
	grepTextStage
)

func newRepoGrepWriter(repo string, options RepoGrepOptions, report func(RepoGrepMatch) error) *repoGrepWriter {
	return &repoGrepWriter{
		repo:        repo,
		prefix:      originHeadReference + ":",
		lineNumbers: options.LineNumbers && isFalse(options.FilesWithMatches),
		filesOnly:   options.FilesWithMatches,
		report:      report,
		stage:       grepPathStage,
	}
}
