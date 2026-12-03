package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/progress"
)

// --- Files ---

func (m bucketsModel) filesStatus() string {
	if err := m.errs.get(m.errorScope()...); err != nil {
		return m.statusText()
	}
	if m.cancelling() {
		return m.statusText()
	}
	if m.filterScope == filterFiles {
		return m.filterView(len(m.files.items), len(m.files.full))
	}
	return clean(m.detailMessage)
}

func (m bucketsModel) filesHints() []keyHint {
	if hints := filterHints(m.filterActive); hints != nil {
		return hints
	}
	hints := func(presses ...string) []keyHint {
		return screenHints(screenIDFiles, m.access, m.currentBucketName(), m.files.prefix, presses...)
	}
	if !m.loading && len(m.files.items) == 0 {
		// Nothing to act on: only the folder's own actions.
		return hints("u", "n", "/")
	}
	return hints("d", "u", "s", "x", "n", "/", " ", "i")
}

// browseVisibleRows returns how many file rows fit in the Files panel: its
// body less the location head, the column header and its rule.
func (m bucketsModel) browseVisibleRows() int {
	_, height := m.size()
	return max(1, m.filesChrome(m.filesWidth()).bodyRows(height)-len(m.locationHead("", "", 1))-2)
}

// filesChrome is the Files panel without its body.
func (m bucketsModel) filesChrome(width int) panel {
	return panel{tabs: detailTabs, active: 0, keepLast: true, status: m.filesStatus(), notice: denialNotice(m.noticeErr(), "", innerWidth(width), m.detailsKey())}
}

// gutterWidth is the Files row gutter: a cursor column ("▸ ") and a mark
// column ("✓ "). Headers, the location line and names start after it.
const gutterWidth = 4

// locationHead is the top of a bucket panel: a padding row, the s3:// path
// indented to the NAME column, and a blank row. Below height 16 the padding
// row goes first, then (below 12) the blank row; never the path.
func (m bucketsModel) locationHead(bucket, prefix string, inner int) []string {
	_, height := m.size()
	path := strings.Repeat(" ", gutterWidth) + m.locationLine(bucket, prefix, max(1, inner-gutterWidth))
	switch {
	case height < 12:
		return []string{path}
	case height < 16:
		return []string{path, ""}
	}
	return []string{"", path, ""}
}

// locationLine is s3://bucket/a/b in at most width columns: "s3://" and the
// separators dim, the bucket and parents normal, the last segment bold
// accent, with no trailing slash. A long path is shortened in the middle,
// keeping s3://bucket and as many trailing segments as fit. Segments are
// sanitised.
func (m bucketsModel) locationLine(bucket, prefix string, width int) string {
	segments := []string{clean(bucket)}
	if trimmed := strings.TrimSuffix(prefix, "/"); trimmed != "" {
		for _, part := range strings.Split(trimmed, "/") {
			segments = append(segments, clean(part))
		}
	}
	plainWidth := func(segs []string) int { return ansi.StringWidth("s3://" + strings.Join(segs, "/")) }
	shown := segments
	if plainWidth(segments) > width && len(segments) > 1 {
		shown = nil
		for keep := len(segments) - 2; keep >= 1; keep-- {
			try := append([]string{segments[0], "…"}, segments[len(segments)-keep:]...)
			if plainWidth(try) <= width {
				shown = try
				break
			}
		}
		if shown == nil {
			last := segments[len(segments)-1]
			room := width - plainWidth([]string{segments[0], "…", ""})
			if room < 4 {
				return dimStyle.Render(middleTruncate("s3://"+strings.Join(segments, "/"), width))
			}
			shown = []string{segments[0], "…", middleTruncate(last, room)}
		}
	}
	if plainWidth(shown) > width {
		return dimStyle.Render(middleTruncate("s3://"+strings.Join(shown, "/"), width))
	}
	var b strings.Builder
	b.WriteString(dimStyle.Render("s3://"))
	for i, segment := range shown {
		if i > 0 {
			b.WriteString(dimStyle.Render("/"))
		}
		switch {
		case i == len(shown)-1:
			b.WriteString(locationLastStyle.Render(segment))
		case segment == "…":
			b.WriteString(dimStyle.Render(segment))
		default:
			b.WriteString(segment)
		}
	}
	return b.String()
}

// fileColumns lays out NAME | SIZE | MODIFIED in an inner width.
type fileColumns struct {
	name, size, modified int
}

// The name column takes the room it needs, up to the remaining width, so
// sizes sit next to short names instead of across a wide gap.
func newFileColumns(inner int, items []awsClient.BrowseItem) fileColumns {
	c := fileColumns{size: 10, modified: 16}
	if inner < 56 {
		c.modified = 0
	}
	room := inner - gutterWidth - 2 - c.size
	if c.modified > 0 {
		room -= 2 + c.modified
	}
	longest := 24
	for _, item := range items {
		longest = max(longest, ansi.StringWidth(itemLabel(item))+2)
	}
	c.name = max(8, min(room, longest))
	return c
}

func (c fileColumns) header() string {
	line := strings.Repeat(" ", gutterWidth) + pad("NAME", c.name) + "  " + padRight("SIZE", c.size)
	if c.modified > 0 {
		line += "  " + pad("MODIFIED", c.modified)
	}
	return line
}

func fileSizeText(item awsClient.BrowseItem) string {
	if item.IsFolder {
		return "—"
	}
	return progress.FormatBytes(item.Size)
}

func fileModifiedText(item awsClient.BrowseItem) string {
	if item.IsFolder || item.LastModified.IsZero() {
		return "—"
	}
	return item.LastModified.Local().Format("2006-01-02 15:04")
}

// row renders one file row behind the gutter: "▸ " on the cursor row, then
// "✓ " when the row is marked with Space. The cursor row is plain text on
// the highlight; a marked row is tinted across the inner width with its name
// in bold accent. SIZE and MODIFIED start at the same column on every row.
func (c fileColumns) row(item awsClient.BrowseItem, inner int, cursor, marked bool) string {
	name := middleTruncate(itemLabel(item), c.name)
	size := fileSizeText(item)
	modified := fileModifiedText(item)
	mark := "  "
	if marked {
		mark = "✓ "
	}
	if cursor {
		line := mark + pad(name, c.name) + "  " + padRight(size, c.size)
		if c.modified > 0 {
			line += "  " + pad(modified, c.modified)
		}
		return cursorRow(line, inner)
	}
	// Each piece carries the row's background, so a reset inside the row
	// does not end the tint.
	style := func(s lipgloss.Style) lipgloss.Style { return s }
	if marked {
		style = func(s lipgloss.Style) lipgloss.Style { return s.Inherit(markedRowStyle) }
	}
	plain := style(lipgloss.NewStyle())
	nameStyle := lipgloss.NewStyle()
	switch {
	case marked:
		nameStyle = markedNameStyle
	case item.IsFolder:
		nameStyle = folderStyle
	}
	gutter := plain.Render("  ")
	if marked {
		gutter += style(accentStyle).Render("✓") + plain.Render(" ")
	} else {
		gutter += plain.Render("  ")
	}
	line := gutter + style(nameStyle).Render(name) + plain.Render(strings.Repeat(" ", max(0, c.name-ansi.StringWidth(name)))+"  "+strings.Repeat(" ", max(0, c.size-ansi.StringWidth(size))))
	if number, unit, ok := strings.Cut(size, " "); ok {
		line += plain.Render(number+" ") + style(dimStyle).Render(unit)
	} else {
		line += style(dimStyle).Render(size)
	}
	used := gutterWidth + c.name + 2 + max(c.size, ansi.StringWidth(size))
	if c.modified > 0 {
		line += plain.Render("  ") + style(dimStyle).Render(modified)
		used += 2 + ansi.StringWidth(modified)
	}
	if marked && used < inner {
		line += plain.Render(strings.Repeat(" ", inner-used))
	}
	return line
}

func (m bucketsModel) filesPanel(width int) panel {
	b := m.open.bucket
	inner := innerWidth(width)
	p := m.filesChrome(width)
	p.hints = m.filesHints()
	head := m.locationHead(b.name, m.files.prefix, inner)
	if m.loading {
		p.lines = append(head, m.spinner.View()+" Loading...")
		return p
	}
	p.right = plural(len(m.files.items), "item")
	if n := len(m.files.selected); n > 0 {
		p.right = fmt.Sprintf("%d selected · %s", n, p.right)
		if !m.filterActive {
			del := hintFor(screenIDFiles, "x")
			del.label = "delete selected"
			p.hints = permitted([]gatedHint{{keyHint{"", fmt.Sprintf("%d selected", n)}, capNone}, del, {keyHint{"Esc", "clear"}, capNone}},
				m.access, m.currentBucketName(), m.files.prefix)
		}
	}
	cols := newFileColumns(inner, m.files.items)
	p.lines = append(head, tableHeader(cols.header(), inner)...)
	if len(m.files.items) == 0 {
		// No table header over an empty or unlisted folder.
		p.lines = head
		if err := m.errs.get(errBrowse); isDenial(err) && m.filterScope == filterNone {
			p.lines = append(p.lines, denialNotice(err, "", inner, m.sectionKey(err))...)
			p.lines = append(p.lines, "", "  Press r to retry.")
			return p
		}
		message := "This folder is empty"
		switch {
		case m.filterScope != filterNone:
			message = "No matches. Esc clears the filter."
		case m.errs.get(errBrowse) != nil:
			message = "This folder could not be listed. Press r to retry."
		}
		p.lines = append(p.lines, "", dimStyle.Render(centre(message, inner)))
		return p
	}
	rows := m.browseVisibleRows()
	cursor, offset := viewportBounds(m.files.list.cursor, m.files.list.offset, len(m.files.items), rows)
	for i := offset; i < min(len(m.files.items), offset+rows); i++ {
		item := m.files.items[i]
		p.lines = append(p.lines, cols.row(item, inner, i == cursor, m.files.selected[item.Key]))
	}
	return p
}

func (m bucketsModel) fileFacts(item awsClient.BrowseItem) []kv {
	folder := clean(m.files.prefix)
	if folder == "" {
		folder = "/"
	}
	if item.IsFolder {
		return []kv{{"In", folder}, {"Type", "Folder"}}
	}
	return []kv{{"In", folder}, {"Size", progress.FormatBytes(item.Size)}, {"Modified", fileModifiedText(item)}}
}

// regionFact is the open bucket's region for the Info panel, when known.
func (m bucketsModel) regionFact() []kv {
	if region := clean(m.currentItem().region); region != "" {
		return []kv{{"Region", region}}
	}
	return nil
}

// fileInfoPanel describes the focused file in a wide terminal.
func (m bucketsModel) fileInfoPanel(width int) panel {
	p := panel{tabs: []string{"Info"}}
	if m.loading {
		return p
	}
	inner := innerWidth(width)
	if m.files.list.cursor < 0 || m.files.list.cursor >= len(m.files.items) {
		return m.folderInfoPanel(p, inner)
	}
	item := m.files.items[m.files.list.cursor]
	facts := append(m.fileFacts(item), m.regionFact()...)
	p.lines = append([]string{strongStyle.Render(middleTruncate(itemLabel(item), inner)), ""}, kvBlock(facts, inner)...)
	scope := m.files.prefix
	if item.IsFolder {
		// A focused folder shows its own access, which a focus check fills in.
		scope = item.Key
	}
	if rows := accessRowLines(m.accessRows(m.currentBucketName(), scope), inner); rows != nil {
		p.lines = append(append(p.lines, ""), rows...)
	}
	return p
}

// filesShowInfo reports whether Files has the Info panel: in a wide
// terminal, unless the folder listing was denied. An empty folder still
// describes the folder.
func (m bucketsModel) filesShowInfo() bool {
	width, _ := m.size()
	if width < wideWidth {
		return false
	}
	return len(m.files.items) > 0 || m.loading || !isDenial(m.errs.get(errBrowse)) || m.filterScope != filterNone
}

// folderInfoPanel describes the current folder when no row is focused, as
// in an empty folder: its name, the item count and what these credentials
// may do there.
func (m bucketsModel) folderInfoPanel(p panel, inner int) panel {
	bucket := clean(m.currentBucketName())
	name, parent := bucket, "s3://"+bucket+"/"
	if trimmed := strings.TrimSuffix(clean(m.files.prefix), "/"); trimmed != "" {
		name = trimmed[strings.LastIndex(trimmed, "/")+1:] + "/"
		parent = "/" + strings.TrimSuffix(trimmed, strings.TrimSuffix(name, "/"))
	}
	pairs := []kv{{"In", parent}, {"Type", "Folder"}, {"Contains", plural(len(m.files.items), "item")}}
	pairs = append(pairs, m.regionFact()...)
	p.lines = append([]string{strongStyle.Render(middleTruncate(name, inner)), ""}, kvBlock(pairs, inner)...)
	if rows := accessRowLines(m.accessRows(m.currentBucketName(), m.files.prefix), inner); rows != nil {
		p.lines = append(append(p.lines, ""), rows...)
	}
	return p
}

// filesWidth is the Files panel width: the terminal, less the Info panel
// when it shows.
func (m bucketsModel) filesWidth() int {
	width, _ := m.size()
	if m.filesShowInfo() {
		return width - infoWidth(width)
	}
	return width
}
