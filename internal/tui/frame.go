package tui

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/safetext"
)

// The frame draws every screen as btop-style panels: a plain top bar, then
// rounded boxes whose top border carries the title (and tabs and counts) and
// whose bottom border carries the key hints. Every panel fills exactly the
// width and height it is given, so the hints always sit on the last line.

// keyHint is one "key label" pair in a panel's bottom border.
type keyHint struct{ key, label string }

// cancelWaitHints are the keys while a change runs that can only be asked
// to stop.
var cancelWaitHints = []keyHint{{"Esc/Ctrl+C", "cancel and wait"}}

// panel describes one boxed panel.
type panel struct {
	tabs   []string // titles in the top border; tabs[active] is highlighted
	active int
	right  string   // right-aligned note in the top border, e.g. "2 items"
	lines  []string // body lines; each is fitted to the inner width
	status string   // optional single line pinned above the bottom border
	// notice is a permission notice (noticeLines at the inner width) pinned
	// above the bottom border in place of status.
	notice []string
	// note is a boxed note (noteBox) pinned above the status line; unlike
	// a notice it does not replace the status. A notice, when set, wins.
	note  []string
	hints []keyHint
	// keepLast keeps the last hint when hints are dropped to fit.
	keepLast bool
	// tone colours the border and title; popups use it, panels keep the
	// default.
	tone popupTone
}

// border is the panel's border style for its tone.
func (p panel) border() lipgloss.Style {
	switch p.tone {
	case popupError:
		return noticeBorderStyle
	case popupWarn:
		return warnBorderStyle
	case popupAccent:
		return accentStyle
	}
	return borderStyle
}

// titleStyle is the active title's style for the panel's tone.
func (p panel) titleStyle() lipgloss.Style {
	switch p.tone {
	case popupError:
		return errorStyle
	case popupWarn:
		return warningStyle
	}
	return activeTabStyle
}

// panelPadding is the border plus one column of inner padding on each side.
const panelPadding = 4

func innerWidth(width int) int { return max(1, width-panelPadding) }

// render draws the panel at exactly width x height.
func (p panel) render(width, height int) string {
	width = max(8, width)
	height = max(2, height)
	inner := innerWidth(width)
	rows := height - 2
	out := make([]string, 0, height)
	out = append(out, p.topBorder(width))
	notice := p.pinnedNotice(rows)
	note := p.pinnedNote(rows)
	bodyRows := p.bodyRows(height)
	for i := 0; i < bodyRows; i++ {
		line := ""
		if i < len(p.lines) {
			line = p.lines[i]
		}
		out = append(out, p.row(line, inner))
	}
	for _, line := range note {
		out = append(out, p.row(line, inner))
	}
	if len(notice) > 0 {
		for _, line := range notice {
			out = append(out, p.row(line, inner))
		}
	} else if bodyRows+len(note) < rows {
		out = append(out, p.row(p.status, inner))
	}
	out = append(out, p.bottomBorder(width))
	return strings.Join(out, "\n")
}

// pinnedNotice is the notice when it fits in rows (the rows between the
// borders) with a body line to spare; a panel too small shows none.
func (p panel) pinnedNotice(rows int) []string {
	if len(p.notice) > rows-1 {
		return nil // too small to show it; the caller's status still applies
	}
	return p.notice
}

// pinnedNote is the note, above the notice or the status line, when it
// fits in rows with a body line and those to spare; a panel too small
// shows none.
func (p panel) pinnedNote(rows int) []string {
	spare := 1
	if notice := p.pinnedNotice(rows); len(notice) > 0 {
		spare += len(notice)
	} else if p.status != "" {
		spare++
	}
	if len(p.note) > rows-spare {
		return nil
	}
	return p.note
}

// bodyRows is how many body lines the panel shows at height: the rows
// between the borders, less the pinned note and the pinned notice or the
// status line. Lists size their window with it, so the cursor row never
// sits under a notice.
func (p panel) bodyRows(height int) int {
	rows := max(2, height) - 2
	used := len(p.pinnedNote(rows))
	if notice := p.pinnedNotice(rows); len(notice) > 0 {
		used += len(notice)
	} else if p.status != "" && rows > 0 {
		used++
	}
	return rows - used
}

// box draws the panel width columns wide and as tall as its body, for a
// box inside another panel: a notice or a call to action.
func (p panel) box(width int) []string {
	return strings.Split(p.render(width, len(p.lines)+2), "\n")
}

func (p panel) row(line string, inner int) string {
	side := p.border().Render("│")
	return side + " " + pad(line, inner) + " " + side
}

func (p panel) topBorder(width int) string {
	right := p.right
	tabs := p.tabs
	active := p.active
	bs := p.border()
	for attempt := 0; attempt < 3; attempt++ {
		left := "╭─" + p.renderTabs(tabs, active)
		tail := "─╮"
		if right != "" {
			tail = " " + dimStyle.Render(right) + " ─╮"
		}
		fill := width - ansi.StringWidth(left) - ansi.StringWidth(tail)
		if fill >= 1 {
			return bs.Render("╭─") + strings.TrimPrefix(left, "╭─") + bs.Render(strings.Repeat("─", fill)) + p.styleBorderTail(tail, right)
		}
		switch attempt {
		case 0:
			right = ""
		case 1:
			if len(tabs) > 1 && active >= 0 && active < len(tabs) {
				tabs = []string{tabs[active]}
				active = 0
			}
		}
	}
	// Only the active title is left; shorten it.
	title := ""
	if active >= 0 && active < len(tabs) {
		title = tabs[active]
	}
	room := max(0, width-9)
	left := "╭─"
	if room > 0 && title != "" {
		left += bs.Render("┤") + " " + p.titleStyle().Render(truncate(title, room)) + " " + bs.Render("├")
	}
	fill := max(0, width-ansi.StringWidth(left)-1)
	return truncate(bs.Render("╭─")+strings.TrimPrefix(left, "╭─")+bs.Render(strings.Repeat("─", fill)+"╮"), width)
}

func (p panel) styleBorderTail(tail, right string) string {
	if right == "" {
		return p.border().Render(tail)
	}
	return " " + dimStyle.Render(right) + " " + p.border().Render("─╮")
}

func (p panel) renderTabs(tabs []string, active int) string {
	bs := p.border()
	var b strings.Builder
	for i, t := range tabs {
		if i > 0 {
			b.WriteString(bs.Render("─"))
		}
		if i == active {
			b.WriteString(bs.Render("┤") + " " + p.titleStyle().Render(t) + " " + bs.Render("├"))
		} else {
			b.WriteString(" " + dimStyle.Render(t) + " ")
		}
	}
	return b.String()
}

func (p panel) bottomBorder(width int) string {
	avail := width - 4 // "╰─" and "─╯"
	var middle string
	if len(p.hints) > 0 {
		middle = p.renderHints(fitHints(p.hints, avail, p.keepLast))
	}
	fill := max(0, width-4-ansi.StringWidth(middle))
	return p.border().Render("╰─") + middle + p.border().Render(strings.Repeat("─", fill)+"─╯")
}

// cursorRow is the row under the cursor: "▸ " then plain, highlighted
// across inner columns. plain carries no styles of its own.
func cursorRow(plain string, inner int) string {
	return rowSelectedStyle.Render(pad("▸ "+plain, inner))
}

// choiceLines is a pick list: every item indented past the cursor column,
// the one at cursor (an index into items) highlighted. Line i is item i,
// so the cursor's line in the result is cursor.
func choiceLines(items []string, cursor, inner int) []string {
	lines := make([]string, len(items))
	for i, item := range items {
		if i == cursor {
			lines[i] = cursorRow(item, inner)
			continue
		}
		lines[i] = "  " + item
	}
	return lines
}

// centre indents s to sit in the middle of width columns.
func centre(s string, width int) string {
	return strings.Repeat(" ", max(0, (width-ansi.StringWidth(s))/2)) + s
}

// indentLines indents each line n columns, for a box inside a section.
func indentLines(lines []string, n int) []string {
	for i := range lines {
		lines[i] = strings.Repeat(" ", n) + lines[i]
	}
	return lines
}

// tableHeader is a table's header line, bold, and a thin dim rule under it
// from the header's indent to the inner width less the same indent.
func tableHeader(cells string, inner int) []string {
	indent := len(cells) - len(strings.TrimLeft(cells, " "))
	rule := strings.Repeat(" ", indent) + dimStyle.Render(strings.Repeat("─", max(1, inner-2*indent)))
	return []string{tableHeaderTextStyle.Render(cells), rule}
}

func hintWidth(h keyHint) int { return ansi.StringWidth(h.key) + ansi.StringWidth(h.label) + 3 }

// fitHints keeps hints in priority order while they fit in avail columns.
// With keepLast, the last hint is always kept.
func fitHints(hints []keyHint, avail int, keepLast bool) []keyHint {
	if len(hints) == 0 {
		return nil
	}
	var last *keyHint
	if keepLast && len(hints) > 1 {
		last = &hints[len(hints)-1]
		hints = hints[:len(hints)-1]
	}
	used := 0
	if last != nil {
		used = hintWidth(*last)
	}
	var out []keyHint
	for _, h := range hints {
		w := hintWidth(h)
		if used > 0 {
			w++ // separator
		}
		if used+w > avail {
			break
		}
		out = append(out, h)
		used += w
	}
	if last != nil && hintWidth(*last) <= avail {
		out = append(out, *last)
	}
	return out
}

// renderHints joins hints with the border's rule. The details key is bold
// red, as in a notice.
func (p panel) renderHints(hints []keyHint) string {
	parts := make([]string, len(hints))
	for i, h := range hints {
		switch {
		case h.key == "":
			parts[i] = " " + helpStyle.Render(h.label) + " "
		case h.label == "details" && (h.key == "!" || h.key == "ctrl+o"):
			parts[i] = " " + detailsKeyStyle.Render(h.key) + " " + helpStyle.Render(h.label) + " "
		default:
			parts[i] = " " + accentStyle.Render(h.key) + " " + helpStyle.Render(h.label) + " "
		}
	}
	return strings.Join(parts, p.border().Render("─"))
}

// joinColumns places rendered blocks side by side. Each block must already
// have the same number of lines and a fixed width per block.
func joinColumns(blocks ...string) string {
	var split [][]string
	rows := 0
	for _, b := range blocks {
		lines := strings.Split(b, "\n")
		split = append(split, lines)
		rows = max(rows, len(lines))
	}
	out := make([]string, rows)
	for i := range out {
		for _, lines := range split {
			if i < len(lines) {
				out[i] += lines[i]
			}
		}
	}
	return strings.Join(out, "\n")
}

// Popups. Every task that opens over a screen (a dialog, a list to pick
// from, a review, a progress meter) is drawn by popupFrame: a rounded box
// centred over the screen it was opened from, which stays visible behind
// it, dimmed. Places you navigate between stay full pages.

// popupSize is one of the three popup sizes.
type popupSize int

const (
	// popupSmall is about 50 columns and as tall as its content.
	popupSmall popupSize = iota
	// popupMedium is about 72 columns and up to about 70% of the height.
	popupMedium
	// popupLarge is about 80% of the width and 80% of the height.
	popupLarge
)

// popupTone colours a popup's border and title.
type popupTone int

const (
	popupTask   popupTone = iota // accent: a task
	popupError                   // red: an error or failure
	popupWarn                    // amber: a warning, or a secret on show
	popupAccent                  // accent border: a call to action
)

// popupDims is the popup's width and its tallest height in a body width x
// height wide (the area below the top bar). A popup keeps a margin of at
// least one column and one line, so the screen's frame shows around it;
// on a small terminal every size grows to nearly fill it.
func popupDims(size popupSize, width, height int) (w, maxH int) {
	limitW := max(20, width-2)
	limitH := max(3, height-2)
	switch size {
	case popupSmall:
		w, maxH = 50, limitH
	case popupMedium:
		w, maxH = 72, max(height*7/10, min(limitH, 16))
	default:
		w, maxH = max(width*8/10, min(limitW, 72)), max(height*8/10, min(limitH, 18))
	}
	return min(w, limitW), min(maxH, limitH)
}

// popupInner is the text width inside a popup of size.
func popupInner(size popupSize, width int) int {
	w, _ := popupDims(size, width, 24)
	return innerWidth(w)
}

// popupFrame describes one popup.
type popupFrame struct {
	title string
	// step and steps put "· step/steps" after the title, for a flow of
	// several steps in one popup.
	step, steps int
	size        popupSize
	tone        popupTone
	// lines is the body, one entry per line; body is wrapped text used
	// when lines is nil.
	lines []string
	body  string
	// status is one line pinned above the bottom border.
	status   string
	hints    []keyHint
	keepLast bool
	// offset is the first body line shown when the body is taller than the
	// popup; cursor, when not negative, is a body line kept in view.
	offset, cursor int
	// fit makes a large popup only as tall as its content.
	fit bool
}

// titleText is the title with its step counter.
func (f popupFrame) titleText() string {
	if f.steps > 1 && f.step > 0 {
		return fmt.Sprintf("%s · %d/%d", f.title, f.step, f.steps)
	}
	return f.title
}

// bodyLines is the body fitted to inner columns.
func (f popupFrame) bodyLines(inner int) []string {
	if f.lines != nil {
		return f.lines
	}
	return wrap(strings.TrimRight(f.body, "\n"), inner)
}

// wrap is the one word wrapper: it breaks s into lines of at most width
// columns at spaces only, so a path or a name with hyphens stays whole
// where it can, and breaks a word longer than width where it must. The
// newlines in s are kept.
func wrap(s string, width int) []string {
	width = max(1, width)
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if ansi.StringWidth(line) <= width {
			out = append(out, line)
			continue
		}
		cur := ""
		for i, word := range strings.Split(line, " ") {
			candidate := word
			if i > 0 {
				candidate = cur + " " + word
			}
			switch {
			case ansi.StringWidth(candidate) <= width:
				cur = candidate
			case strings.TrimSpace(ansi.Strip(cur)) != "":
				out = append(out, strings.TrimRight(cur, " "))
				cur = word
			default:
				cur = candidate
			}
			if ansi.StringWidth(cur) > width {
				parts := breakLong(cur, width)
				out = append(out, parts[:len(parts)-1]...)
				cur = parts[len(parts)-1]
			}
		}
		out = append(out, cur)
	}
	return out
}

// breakLong breaks a line wider than width. A path breaks after a "/" and
// its continuation lines keep the line's indent; anything else breaks hard.
func breakLong(s string, width int) []string {
	if !strings.Contains(ansi.Strip(s), "/") {
		return strings.Split(ansi.Hardwrap(s, width, true), "\n")
	}
	body := strings.TrimLeft(s, " ")
	indent := s[:len(s)-len(body)]
	parts := strings.Split(wrapPath(body, max(1, width-len(indent))), "\n")
	for i := range parts {
		parts[i] = indent + parts[i]
	}
	return parts
}

// bodyRows is how many body lines show in a popup of size at its tallest,
// less the status line when there is one.
func bodyRows(size popupSize, width, height int, status bool) int {
	_, h := popupDims(size, width, height)
	rows := h - 2
	if status {
		rows--
	}
	return max(1, rows)
}

// box draws the popup on its own, sized for a body width x height.
func (f popupFrame) box(width, height int) string {
	w, maxH := popupDims(f.size, width, height)
	inner := innerWidth(w)
	lines := f.bodyLines(inner)
	extra := 2
	if f.status != "" {
		extra++
	}
	h := min(maxH, len(lines)+extra)
	if f.size == popupLarge && !f.fit {
		h = maxH
	}
	h = max(min(maxH, extra+1), h)
	rows := max(1, h-extra)
	offset := f.offset
	if f.cursor >= 0 && f.cursor < len(lines) {
		_, offset = viewportBounds(f.cursor, offset, len(lines), rows)
	}
	offset = max(0, min(offset, max(0, len(lines)-rows)))
	p := panel{tabs: []string{f.titleText()}, lines: lines[offset:], status: f.status, hints: f.hints, keepLast: f.keepLast, tone: f.tone}
	if len(lines) > rows {
		p.right = fmt.Sprintf("%d–%d of %d", offset+1, min(len(lines), offset+rows), len(lines))
	}
	return p.render(w, h)
}

// render draws the popup centred over base, which is dimmed.
func (f popupFrame) render(base string, width, height int) string {
	return centreOver(base, f.box(width, height), width, height)
}

// sgrSequence matches an SGR colour sequence.
var sgrSequence = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// backdropCodes are the sequences around a dimmed line, empty without
// colour.
func backdropCodes() (on, off string) {
	on, off, _ = strings.Cut(backdropStyle.Render("x"), "x")
	return on, off
}

// dimBackdrop is base with its colours removed and its text faint, so a
// popup over it stands out. Only colour sequences are removed: anything
// else is left for the frame's final sanitising, as it would be undimmed.
func dimBackdrop(base string) string {
	backdropOn, backdropOff := backdropCodes()
	lines := strings.Split(base, "\n")
	for i, line := range lines {
		plain := sgrSequence.ReplaceAllString(line, "")
		if plain == "" || backdropOn == "" {
			lines[i] = plain
			continue
		}
		lines[i] = backdropOn + plain + backdropOff
	}
	return strings.Join(lines, "\n")
}

// centreOver places box centred over base, which shows dimmed around it.
func centreOver(base, box string, width, height int) string {
	backdropOn, _ := backdropCodes()
	baseLines := strings.Split(dimBackdrop(base), "\n")
	for len(baseLines) < height {
		baseLines = append(baseLines, "")
	}
	boxLines := strings.Split(box, "\n")
	bw := 0
	for _, l := range boxLines {
		bw = max(bw, ansi.StringWidth(l))
	}
	x := max(0, (width-bw)/2)
	y := max(0, (len(baseLines)-len(boxLines))/2)
	for i, l := range boxLines {
		row := y + i
		if row >= len(baseLines) {
			break
		}
		line := baseLines[row]
		left := ansi.Truncate(line, x, "")
		left += strings.Repeat(" ", max(0, x-ansi.StringWidth(left)))
		right := ""
		if ansi.StringWidth(line) > x+bw {
			right = backdropOn + ansi.TruncateLeft(line, x+bw, "")
		}
		baseLines[row] = left + "\x1b[0m" + l + "\x1b[0m" + right
	}
	return strings.Join(baseLines, "\n")
}

// topBar is the single plain line above the panels: left text and an
// optional right-aligned note.
func topBar(left, right string, width int) string {
	if right != "" {
		gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
		if gap >= 2 {
			return left + strings.Repeat(" ", gap) + right
		}
		// Only the identity is left and it does not fit: shorten it rather
		// than drop it (narrower than any supported terminal).
		if room := width - ansi.StringWidth(left) - 2; room >= 4 {
			right = middleTruncate(ansi.Strip(right), room)
			gap = width - ansi.StringWidth(left) - ansi.StringWidth(right)
			return left + strings.Repeat(" ", gap) + strongStyle.Render(right)
		}
	}
	return truncate(left, width)
}

// clean is the one way text from outside s3m reaches a screen: object keys
// and prefixes, bucket, user, key and profile names, server file names,
// URLs and error text. It shows control characters, escape sequences and
// direction overrides as visible escapes (see safetext.Clean), so a name
// cannot move the cursor, restyle or clear the screen, or disguise itself.
// Raw values stay in the model for API calls; only what is drawn is clean.
func clean(s string) string { return safetext.Clean(s) }

// label is the bucket name as shown.
func (b bucketItem) label() string { return clean(b.name) }

// label is the user name as shown.
func (u userItem) label() string { return clean(u.name) }

// label is the user name as shown.
func (u bucketUserItem) label() string { return clean(u.username) }

// label is the prefix as shown.
func (p prefixItem) label() string { return clean(p.prefix) }

// itemLabel is a listed object or folder name as shown.
func itemLabel(item awsClient.BrowseItem) string { return clean(item.Name) }

// middleTruncate shortens s to width columns by replacing its middle with
// "…", keeping the start and the end (and so a file extension or a
// folder's trailing slash).
func middleTruncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= width {
		return s
	}
	if width == 1 {
		return "…"
	}
	runes := []rune(s)
	tailWant := (width - 1) / 3
	if dot := strings.LastIndex(s, "."); dot > 0 {
		ext := ansi.StringWidth(s[dot:])
		if ext <= 8 && ext > tailWant && ext < width-2 {
			tailWant = ext
		}
	}
	headWant := width - 1 - tailWant
	var head, tail []rune
	w := 0
	for _, r := range runes {
		rw := ansi.StringWidth(string(r))
		if w+rw > headWant {
			break
		}
		head = append(head, r)
		w += rw
	}
	w = 0
	for i := len(runes) - 1; i >= 0; i-- {
		rw := ansi.StringWidth(string(runes[i]))
		if w+rw > tailWant {
			break
		}
		tail = append([]rune{runes[i]}, tail...)
		w += rw
	}
	return string(head) + "…" + string(tail)
}

// section is a small dim uppercase heading.
func section(title string) string { return sectionStyle.Render(strings.ToUpper(title)) }

// kv is one label/value pair of a key-value block.
type kv struct{ label, value string }

// kvFit is how kvBlock fits a value too wide for its row.
type kvFit int

const (
	// kvShorten shortens the value in the middle (losing its styles), so a
	// path keeps its file name.
	kvShorten kvFit = iota
	// kvWrap wraps the value onto lines hung under the value column, at
	// "/", "?", "&" or "=" where it can, so a URL reads whole.
	kvWrap
)

// kvRoom is the room kvBlock leaves for a value of pairs at width.
func kvRoom(pairs []kv, width int) int {
	labelWidth := 0
	for _, p := range pairs {
		labelWidth = max(labelWidth, ansi.StringWidth(p.label))
	}
	return max(4, width-labelWidth-5)
}

// kvBlock renders label/value rows indented two columns, labels dim and
// padded to a common width, values in the normal colour. With width > 0 a
// value too wide for its row is fitted by fit (kvShorten by default).
func kvBlock(pairs []kv, width int, fit ...kvFit) []string {
	mode := kvShorten
	if len(fit) > 0 {
		mode = fit[0]
	}
	labelWidth := 0
	for _, p := range pairs {
		labelWidth = max(labelWidth, ansi.StringWidth(p.label))
	}
	room := kvRoom(pairs, width)
	hang := strings.Repeat(" ", labelWidth+5)
	lines := make([]string, 0, len(pairs))
	for _, p := range pairs {
		value := p.value
		if width > 0 && ansi.StringWidth(value) > room {
			if mode == kvWrap {
				rows := strings.Split(ansi.Wrap(value, room, "/?&="), "\n")
				lines = append(lines, "  "+dimStyle.Render(pad(p.label, labelWidth))+"   "+rows[0])
				for _, row := range rows[1:] {
					lines = append(lines, hang+row)
				}
				continue
			}
			value = middleTruncate(ansi.Strip(value), room)
		}
		lines = append(lines, "  "+dimStyle.Render(pad(p.label, labelWidth))+"   "+value)
	}
	return lines
}

// dotState is what a coloured dot means. Each dot has one meaning, and a
// text label always accompanies it, so colour is never the only signal.
type dotState int

const (
	dotUnknown  dotState = iota // nothing known: no dot, the text says why
	dotGood                     // green ●: allowed
	dotBad                      // red ●: not permitted
	dotPending                  // a check is on its way: no dot, "checking…"
	dotPublic                   // amber ◉: public
	dotInactive                 // grey ○: an inactive key
)

// stateDot is the indicator for a state, one column wide.
func stateDot(s dotState) string {
	switch s {
	case dotGood:
		return dotGoodStyle.Render("●")
	case dotBad:
		return dotBadStyle.Render("●")
	case dotPublic:
		return dotPublicStyle.Render("◉")
	case dotInactive:
		return dimStyle.Render("○")
	}
	return " "
}

// dotLegend is the line that ends the Commands panel.
func dotLegend() string {
	return stateDot(dotGood) + " allowed  " + stateDot(dotBad) + " not permitted  " + stateDot(dotPublic) + " public  " + stateDot(dotInactive) + " inactive"
}

// accessRow is one line of a "Your access" section: a capability, its
// state and where that was learned. The capability record fills these.
type accessRow struct {
	label string
	state dotState
	note  string
	short string // yes, no, ? or checking…, for a narrow panel
}

// accessRowLines renders a "Your access" section, or nil when there is no data.
func accessRowLines(rows []accessRow, width int) []string {
	if len(rows) == 0 {
		return nil
	}
	labelWidth := 0
	for _, r := range rows {
		labelWidth = max(labelWidth, ansi.StringWidth(r.label))
	}
	// A panel too narrow for any note shows a short word by every dot.
	room := width - 2 - 2 - labelWidth - 3
	narrow := false
	for _, r := range rows {
		narrow = narrow || ansi.StringWidth(r.note) > room
	}
	lines := []string{section("Your access")}
	for _, r := range rows {
		line := "  " + stateDot(r.state) + " " + pad(r.label, labelWidth)
		note := r.note
		if narrow {
			note = truncate(r.short, max(1, room))
		}
		if note != "" {
			line += "   " + dimStyle.Render(note)
		}
		lines = append(lines, line)
	}
	return lines
}

// meterBar is a btop-style progress meter: ■■■■□□□□  62%.
func meterBar(fraction float64, width int) string {
	fraction = max(0, min(1, fraction))
	cells := max(4, width-5)
	done := int(fraction * float64(cells))
	return accentStyle.Render(strings.Repeat("■", done)) + dimStyle.Render(strings.Repeat("□", cells-done)) + " " + fmt.Sprintf("%3.0f%%", fraction*100)
}

// wrapPath breaks a path into lines of at most width columns after a "/",
// so folder and file names stay whole. A single segment wider than width
// is broken where it must be.
func wrapPath(path string, width int) string {
	width = max(8, width)
	var lines []string
	line := ""
	for _, part := range strings.SplitAfter(path, "/") {
		if part == "" {
			continue
		}
		if line != "" && ansi.StringWidth(line)+ansi.StringWidth(part) > width {
			lines = append(lines, line)
			line = ""
		}
		line += part
		for ansi.StringWidth(line) > width {
			lines = append(lines, ansi.Truncate(line, width, ""))
			line = ansi.TruncateLeft(line, width, "")
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
