package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func viewportBounds(cursor, offset, count, rows int) (int, int) {
	rows = max(1, rows)
	cursor = max(0, min(cursor, count-1))
	offset = max(0, min(offset, max(0, count-rows)))
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+rows {
		offset = cursor - rows + 1
	}
	return cursor, offset
}

func fitTerminal(content string, width, height int) string {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i := range lines {
		lines[i] = truncate(lines[i], width)
	}
	return strings.Join(lines, "\n")
}

// Wrap paragraphs using terminal columns, including wide glyphs and ANSI text.
func wrapText(content string, width int) string {
	return ansi.Hardwrap(content, max(1, width), true)
}

func renderPanel(title, body, footer string, width, height int) string {
	return renderScrollablePanel(title, body, footer, width, height, 0)
}

// renderScrollablePanel draws a full-size boxed panel with title in the top
// border and footer in the bottom border. The body wraps and scrolls.
func renderScrollablePanel(title, body, footer string, width, height, offset int) string {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	lines := strings.Split(strings.TrimRight(wrapText(body, innerWidth(width)), "\n"), "\n")
	available := max(1, height-2)
	offset = max(0, min(offset, max(0, len(lines)-available)))
	return panel{tabs: []string{title}, lines: lines[offset:], footer: footer}.render(width, height)
}

// renderUnboxed draws a title, a body and a footer pinned to the last line
// without side borders, for text the user copies by hand.
func renderUnboxed(title, body, footer string, width, height int) string {
	lines := strings.Split(strings.TrimRight(wrapText(body, max(1, width)), "\n"), "\n")
	rows := max(1, height-3)
	if len(lines) > rows {
		lines = lines[:rows]
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	head := activeTabStyle.Render(truncate(title, width)) + "\n" + separator(width)
	return fitTerminal(head+"\n"+strings.Join(lines, "\n")+"\n"+helpStyle.Render(truncate(footer, width)), width, height)
}

// listMove applies a navigation key to a cursor over count rows. Up and Down
// (and k and j when vim is true) wrap around the ends; PgUp and PgDn move a
// page and stop at the ends; Home and End jump to the first and last row.
// ok is false when key is not a navigation key. With one row or none the
// cursor stays on the first row. Callers pass the result through
// viewportBounds so the viewport follows a wrap.
func listMove(key string, cursor, count, page int, vim bool) (int, bool) {
	if vim {
		switch key {
		case "k":
			key = "up"
		case "j":
			key = "down"
		}
	}
	switch key {
	case "up", "down", "pgup", "pgdown", "home", "end":
	default:
		return cursor, false
	}
	if count <= 1 {
		return 0, true
	}
	cursor = max(0, min(cursor, count-1))
	page = max(1, page)
	switch key {
	case "up":
		cursor--
		if cursor < 0 {
			cursor = count - 1
		}
	case "down":
		cursor++
		if cursor >= count {
			cursor = 0
		}
	case "pgup":
		cursor = max(0, cursor-page)
	case "pgdown":
		cursor = min(count-1, cursor+page)
	case "home":
		cursor = 0
	case "end":
		cursor = count - 1
	}
	return cursor, true
}
