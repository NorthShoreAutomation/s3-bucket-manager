package tui

import "strings"

// listState is a list's cursor and its first visible row. The offset is
// sticky: the view scrolls only when the cursor leaves it.
type listState struct{ cursor, offset int }

// move applies a navigation key (see listMove) over count rows, rows of
// them visible, and reports whether key was one. Either way the cursor is
// left on a row and in view.
func (l *listState) move(key string, count, rows int) bool {
	cursor, ok := listMove(key, l.cursor, count, rows, true)
	l.cursor = cursor
	l.clamp(count, rows)
	return ok
}

// clamp keeps the cursor on one of count rows and in a view rows tall.
func (l *listState) clamp(count, rows int) {
	l.cursor, l.offset = viewportBounds(l.cursor, l.offset, count, rows)
}

// window is the rows to draw, [start, end), for count rows in a view rows
// tall.
func (l listState) window(count, rows int) (start, end int) {
	_, start = viewportBounds(l.cursor, l.offset, count, rows)
	return start, min(count, start+max(1, rows))
}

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

// screenSize is width x height, with 80x24 for a size not yet known (the
// first frame comes before the terminal reports its size).
func screenSize(width, height int) (int, int) {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	return width, height
}

// bodySize is screenSize for the area below the one-row top bar, where
// width and height are already that area's.
func bodySize(width, height int) (int, int) {
	if height <= 0 {
		_, screen := screenSize(0, 0)
		height = screen - 1
	}
	return screenSize(width, height)
}

func fitTerminal(content string, width, height int) string {
	width, height = screenSize(width, height)
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i := range lines {
		lines[i] = truncate(lines[i], width)
	}
	return strings.Join(lines, "\n")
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
