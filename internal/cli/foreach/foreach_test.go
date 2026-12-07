package foreach

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSelectOrchestrator(t *testing.T) {
	cases := []struct {
		name      string
		installed []string
		requested string
		want      string
	}{
		{name: "Rex takes priority across PATH entries", installed: []string{"herdr", "rex"}, requested: "auto", want: "rex"},
		{name: "Herdr is the fallback", installed: []string{"herdr"}, requested: "auto", want: "herdr"},
		{name: "Desktop without TUI", installed: []string{"herdr-app"}, requested: "auto", want: "herdr"},
		{name: "explicit Herdr overrides Rex", installed: []string{"rex", "herdr"}, requested: "herdr", want: "herdr"},
		{name: "neither on PATH", requested: "auto"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir()
			for _, name := range tc.installed {
				directory := t.TempDir()
				require.NoError(t, os.WriteFile(filepath.Join(directory, name), nil, 0o700))
				path += string(os.PathListSeparator) + directory
			}
			t.Setenv("PATH", path)
			selected, err := selectOrchestrator(tc.requested)
			if tc.want == "" {
				require.ErrorContains(t, err, "requires rex or herdr on PATH")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, selected)
		})
	}
}

func TestJobsFlagValidation(t *testing.T) {
	t.Parallel()
	command := New(Dependencies{})
	flag := command.Flags().Lookup("jobs")
	require.NotNil(t, flag)
	require.Equal(t, "4", flag.DefValue)

	command.SetArgs([]string{"wave", "--jobs", "-1", "--", "true"})
	err := command.Execute()
	require.ErrorContains(t, err, "--jobs must not be negative")
}
