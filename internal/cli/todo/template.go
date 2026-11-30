package todo

import (
	"bufio"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed template.md
var todoTemplate string

// previousTemplateFingerprints lists SHA-256 hex digests of retired TODO.md
// templates so existing files can be upgraded without preserving old template
// text. Before editing template.md, run `sha256sum internal/cli/todo/template.md`
// and append the digest here.
var previousTemplateFingerprints = []string{
	// Initial PR stack template (v0.30.0).
	"38674fe8aef630bc2e4eaa7d710410ee6f6b5030a166ac50782effffe2f90f9d",
}

type todoTemplatePrompt struct {
	reader      *bufio.Reader
	output      io.Writer
	interactive bool
}

func initializeTodoFile(path string, prompt todoTemplatePrompt) error {
	return syncTodoTemplate(path, todoTemplate, previousTemplateFingerprints, prompt)
}

func syncTodoTemplate(path, template string, retiredFingerprints []string, prompt todoTemplatePrompt) error {
	contents, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return writeTodoFile(path, template)
	}
	if err != nil {
		return err
	}
	if len(contents) == 0 {
		return writeTodoFile(path, template)
	}

	updated, changed, err := updatedTodoContents(path, string(contents), template, retiredFingerprints, prompt)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	return writeTodoFile(path, updated)
}

func writeTodoFile(path, contents string) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(root.WriteFile(filepath.Base(path), []byte(contents), 0o644), root.Close())
}

func updatedTodoContents(path, contents, template string, retiredFingerprints []string, prompt todoTemplatePrompt) (string, bool, error) {
	header, body, hasSeparator := splitTemplateHeader(contents)
	if hasSeparator {
		fingerprint := templateFingerprint(header)
		if fingerprint == templateFingerprint(template) {
			return "", false, nil
		}
		if slices.Contains(retiredFingerprints, fingerprint) {
			return template + body, true, nil
		}
	}
	if !prompt.interactive {
		return "", false, nil
	}
	prepend, err := promptPrependTemplate(prompt.reader, prompt.output, path)
	if err != nil {
		return "", false, err
	}
	if !prepend {
		return "", false, nil
	}
	return prependTemplate(template, contents), true, nil
}

func templateFingerprint(text string) string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func splitTemplateHeader(contents string) (header, body string, ok bool) {
	offset := 0
	for offset < len(contents) {
		next := strings.IndexByte(contents[offset:], '\n')
		var lineEnd, nextOffset int
		if next < 0 {
			lineEnd = len(contents)
			nextOffset = len(contents)
		} else {
			lineEnd = offset + next
			nextOffset = lineEnd + 1
		}
		line := strings.TrimSuffix(contents[offset:lineEnd], "\r")
		if line == "---" {
			return contents[:nextOffset], contents[nextOffset:], true
		}
		offset = nextOffset
	}
	return "", "", false
}

func prependTemplate(template, contents string) string {
	if strings.HasPrefix(contents, "\n") || strings.HasPrefix(contents, "\r\n") {
		return template + contents
	}
	return template + "\n" + contents
}

func promptPrependTemplate(reader *bufio.Reader, output io.Writer, path string) (bool, error) {
	for {
		if _, err := fmt.Fprintf(output, "%s does not match the current template. Prepend the template? [y/N] ", path); err != nil {
			return false, err
		}
		answer, err := reader.ReadString('\n')
		if err != nil {
			return false, fmt.Errorf("read template prepend choice: %w", err)
		}
		decided, accept, err := parseYesNoAnswer(output, answer)
		if err != nil {
			return false, err
		}
		if decided {
			return accept, nil
		}
	}
}

func parseYesNoAnswer(output io.Writer, answer string) (decided, accept bool, err error) {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, true, nil
	case "", "n", "no":
		return true, false, nil
	default:
		if _, err := fmt.Fprintln(output, "Enter yes or no."); err != nil {
			return true, false, err
		}
		return false, false, nil
	}
}
