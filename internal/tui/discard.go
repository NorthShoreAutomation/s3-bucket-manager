package tui

// discardPrompt guards typed text in a popup: Esc on a field with text
// asks "Discard what you typed? y/N" instead of throwing it away. Only y
// discards; any other key keeps editing. An empty field closes at once.
type discardPrompt struct{ asking bool }

// discardQuestion is the prompt's line.
const discardQuestion = "Discard what you typed? y/N"

// discardHints are the prompt's keys.
var discardHints = []keyHint{{"y", "discard"}, {"n", "keep editing"}}

// key handles a key for the prompt. handled is true when the key was the
// prompt's (Esc, or the answer to the question); discard is true when the
// typed text should go.
func (d *discardPrompt) key(k string, dirty bool) (handled, discard bool) {
	if d.asking {
		d.asking = false
		return true, k == "y" || k == "Y"
	}
	if k != "esc" {
		return false, false
	}
	if !dirty {
		return true, true
	}
	d.asking = true
	return true, false
}

// status is the prompt's status line, or "" when it is not asking.
func (d discardPrompt) status() string {
	if !d.asking {
		return ""
	}
	return warningStyle.Render(discardQuestion)
}
