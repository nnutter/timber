package foreach

import (
	"testing"

	"charm.land/bubbles/v2/textarea"
	"github.com/stretchr/testify/assert"
)

func TestPromptEditorMotions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		keys []string
		want string
	}{
		{name: "next word after punctuation", keys: []string{"w", "w"}, want: "αβ,  |next\nlast"},
		{name: "previous word across lines", keys: []string{"G", "b"}, want: "αβ,  |next\nlast"},
		{name: "end of word", keys: []string{"w", "w", "e"}, want: "αβ,  nex|t\nlast"},
		{name: "top of buffer", keys: []string{"G", "g", "g"}, want: "|αβ,  next\nlast"},
		{name: "logical line down and right", keys: []string{"j", "l"}, want: "αβ,  next\nl|ast"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			editor := textarea.New()
			_ = editor.Focus()
			editor.SetValue("αβ,  next\nlast")
			editor.MoveToBegin()
			mode := promptMode{normal: true}
			for _, key := range test.keys {
				_ = mode.edit(&editor, key)
			}
			_ = mode.edit(&editor, "i")
			editor.InsertString("|")
			assert.Equal(t, test.want, editor.Value())
		})
	}
}
