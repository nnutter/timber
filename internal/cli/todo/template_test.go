package todo

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCurrentTemplateFingerprintIsNotRetired(t *testing.T) {
	t.Parallel()

	header, _, hasSeparator := splitTemplateHeader(todoTemplate)
	require.True(t, hasSeparator, "todoTemplate must include a --- separator")
	assert.NotContains(t, previousTemplateFingerprints, templateFingerprint(header))
}

func TestSyncTodoTemplate(t *testing.T) {
	t.Parallel()

	const (
		oldTemplate = "# TODOs\n\nOld instructions.\n\n---\n"
		newTemplate = "# TODOs\n\nNew instructions.\n\n---\n"
	)
	retired := []string{templateFingerprint(oldTemplate)}

	type syncCase struct {
		name        string
		initial     *string
		interactive bool
		input       string
		want        string
		wantPrompt  bool
		wantRetry   bool
	}

	cases := []syncCase{
		{
			name: "missing file writes template",
			want: newTemplate,
		},
		{
			name:    "empty file writes template",
			initial: new(""),
			want:    newTemplate,
		},
		{
			name:        "current template untouched without prompt",
			initial:     new(newTemplate),
			interactive: true,
			want:        newTemplate,
		},
		{
			name:        "current template with items untouched without prompt",
			initial:     new(newTemplate + "\n- [ ] keep me\n"),
			interactive: true,
			want:        newTemplate + "\n- [ ] keep me\n",
		},
		{
			name:        "retired template upgrades automatically",
			initial:     new(oldTemplate),
			interactive: true,
			want:        newTemplate,
		},
		{
			name:        "retired template preserves items below separator",
			initial:     new(oldTemplate + "\n- [ ] first PR\n  - [x] first commit\n"),
			interactive: true,
			want:        newTemplate + "\n- [ ] first PR\n  - [x] first commit\n",
		},
		{
			name:    "retired template with CRLF upgrades automatically",
			initial: new(strings.ReplaceAll(oldTemplate, "\n", "\r\n") + "\r\n- [ ] item\r\n"),
			want:    newTemplate + "\r\n- [ ] item\r\n",
		},
		{
			name:    "unmatched file non-interactive stays untouched",
			initial: new("- [ ] existing task\n"),
			want:    "- [ ] existing task\n",
		},
		{
			name:        "unmatched file interactive yes prepends template",
			initial:     new("- [ ] existing task\n"),
			interactive: true,
			input:       "yes\n",
			want:        newTemplate + "\n- [ ] existing task\n",
			wantPrompt:  true,
		},
		{
			name:        "unmatched file interactive no stays untouched",
			initial:     new("- [ ] existing task\n"),
			interactive: true,
			input:       "no\n",
			want:        "- [ ] existing task\n",
			wantPrompt:  true,
		},
		{
			name:        "unmatched file interactive default no stays untouched",
			initial:     new("- [ ] existing task\n"),
			interactive: true,
			input:       "\n",
			want:        "- [ ] existing task\n",
			wantPrompt:  true,
		},
		{
			name:        "unmatched file interactive retries invalid answer",
			initial:     new("- [ ] existing task\n"),
			interactive: true,
			input:       "maybe\ny\n",
			want:        newTemplate + "\n- [ ] existing task\n",
			wantPrompt:  true,
			wantRetry:   true,
		},
		{
			name:        "custom header interactive yes prepends template",
			initial:     new("# Custom\n\n---\n\n- [ ] task\n"),
			interactive: true,
			input:       "y\n",
			want:        newTemplate + "\n# Custom\n\n---\n\n- [ ] task\n",
			wantPrompt:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "TODO.md")
			if tc.initial != nil {
				require.NoError(t, os.WriteFile(path, []byte(*tc.initial), 0o644))
			}

			var output bytes.Buffer
			prompt := todoTemplatePrompt{
				reader:      bufio.NewReader(strings.NewReader(tc.input)),
				output:      &output,
				interactive: tc.interactive,
			}

			err := syncTodoTemplate(path, newTemplate, retired, prompt)
			require.NoError(t, err)

			got, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			if tc.wantPrompt {
				assert.Contains(t, output.String(), "Prepend the template? [y/N]")
			} else {
				assert.Empty(t, output.String())
			}
			if tc.wantRetry {
				assert.Contains(t, output.String(), "Enter yes or no.")
			}
		})
	}
}
