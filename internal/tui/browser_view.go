package tui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/model"
)

// Terminals at least this wide show the Info panel beside the main panel.
const wideWidth = 120

// infoWidth is the Info panel width in a wide terminal.
func infoWidth(width int) int { return max(34, min(40, width*28/100)) }

var detailTabs = []string{"Files", "Access", "Details"}

// size is the area the bucket screens draw in, below the top bar.
func (m bucketsModel) size() (int, int) {
	width, height := m.width, m.height
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 23
	}
	return width, height
}

func (m bucketsModel) statusText() string {
	if err := m.errs.get(m.noticeScope()...); err != nil {
		if isDenial(err) {
			// Shown as a permission notice instead (statusNotice).
			return ""
		}
		w, _ := m.size()
		return errorStatus(err, m.detailsKey(), innerWidth(w))
	}
	if m.cancelling() {
		return warningStyle.Render("Cancelling. Waiting for completion...")
	}
	if m.mode == bucketsList {
		return clean(m.message)
	}
	return clean(m.detailMessage)
}

// filterView is the status line while a filter is set.
func (m bucketsModel) filterView(count, total int) string {
	value := m.filterInput.Value()
	if m.filterActive {
		value = m.filterInput.View()
	}
	return fmt.Sprintf("Filter: %s  (%d of %d)", value, count, total)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// --- Dispatch ---

func (m bucketsModel) view() string {
	width, height := m.size()
	if m.errView != nil {
		base := m
		base.errView, base.inspectText = nil, ""
		return m.errView.render(base.view(), width, height)
	}
	if m.inspectText != "" {
		base := m
		base.inspectText = ""
		return m.inspectFrame().render(base.view(), width, height)
	}
	switch m.mode {
	case bucketsList:
		return m.viewList()
	case bucketsCreate, bucketsConfirmDeleteNonEmpty, bucketsOpenByName:
		return m.viewListDialog()
	case bucketDetailPickUser:
		return m.viewPickUser()
	case bucketDetailPickPerm, bucketDetailConfirmRemoveUser:
		return m.viewAccessDialog()
	default:
		return m.viewDetail()
	}
}

// --- Bucket list ---

// listEmptyDenied reports whether ListBuckets was denied and no other
// source supplied a bucket.
func (m bucketsModel) listEmptyDenied() bool {
	return m.listDenied && len(m.items) == 0 && m.filterScope == filterNone
}

// fallbackBuckets lists the buckets known while ListBuckets is denied: the
// key's own s3m policy buckets (with their level), then the buckets opened
// before with this profile, merged. The note says where they came from.
func (m bucketsModel) fallbackBuckets() (items []bucketItem, note string) {
	seen := map[string]int{}
	add := func(item bucketItem) {
		if i, ok := seen[item.name]; ok {
			if items[i].region == "" {
				items[i].region = item.region
			}
			return
		}
		if item.region == "" {
			item.region = m.knownRegions[item.name]
		}
		seen[item.name] = len(items)
		items = append(items, item)
	}
	for _, a := range m.ownBuckets {
		add(bucketItem{name: a.Bucket, access: levelLabel(a.Permission)})
	}
	policyCount := len(items)
	for _, r := range m.recent {
		add(bucketItem{name: r.Name, region: r.Region})
	}
	fromPolicy, fromRecent := policyCount > 0, len(items) > policyCount
	switch {
	case fromPolicy && fromRecent:
		note = noteFromBoth
	case fromPolicy:
		note = noteFromPolicy
	case fromRecent:
		note = noteFromRecent
	default:
		note = noteNoSource
	}
	return items, note
}

func (m bucketsModel) listStatus() string {
	if m.listEmptyDenied() {
		// The empty state already explains the denial.
		return ""
	}
	if m.filterScope == filterBuckets {
		return m.filterView(len(m.items), len(m.fullBuckets))
	}
	return m.statusText()
}

func (m bucketsModel) listHints() []keyHint {
	if m.filterActive {
		return []keyHint{{"Enter", "keep results"}, {"Esc", "clear filter"}}
	}
	if m.loading {
		return []keyHint{{"Esc", "cancel operation"}, {"?", "commands"}}
	}
	if m.listDenied {
		var hints []keyHint
		if len(m.items) > 0 {
			hints = append(hints, keyHint{"Enter", "open"})
		}
		return append(hints, keyHint{"o", "open by name"}, keyHint{"p", "profile"}, keyHint{"q", "quit"}, keyHint{"?", "commands"})
	}
	return []keyHint{{"Enter", "open"}, {"o", "open by name"}, {"/", "filter"}, {"c", "create"}, {"x", "delete"}, {"U", "users"}, {"p", "profile"}, {"q", "quit"}, {"?", "commands"}}
}

// visibleRows returns how many bucket rows fit in the list panel: its body
// less the source note, the column header and its rule.
func (m bucketsModel) visibleRows() int {
	_, height := m.size()
	rows := m.listChrome(m.listWidth()).bodyRows(height) - 2
	if m.listDenied {
		rows-- // source note
	}
	return max(1, rows)
}

// listWidth is the bucket list panel width: the terminal, less the Info
// panel when it shows.
func (m bucketsModel) listWidth() int {
	width, _ := m.size()
	if m.listShowsInfo() {
		return width - infoWidth(width)
	}
	return width
}

// listChrome is the bucket list panel without its body.
func (m bucketsModel) listChrome(width int) panel {
	return panel{tabs: []string{"Buckets"}, hints: permittedHints(m.listHints(), screenIDBuckets, m.access, "", ""), keepLast: true, status: m.listStatus(), notice: m.statusNotice(width)}
}

func (m bucketsModel) listPanel(width int) panel {
	p := m.listChrome(width)
	inner := innerWidth(width)
	if m.loading {
		body := "Loading buckets..."
		if m.deleteProgress != "" {
			body = clean(m.deleteProgress)
		}
		p.lines = []string{m.spinner.View() + " " + body}
		return p
	}
	if len(m.items) > 0 {
		p.right = plural(len(m.fullBucketsOrItems()), "bucket")
	}
	if len(m.items) == 0 {
		switch {
		case m.filterScope != filterNone:
			p.lines = []string{"", "  No matching buckets. Esc clears the filter."}
		case m.listEmptyDenied():
			key := ""
			if m.listDeniedErr != nil {
				key = "!"
			}
			notice := strings.Split(noticeBoxHint(noticeTitle, []string{"This key can't list buckets.", "Needs s3:ListAllMyBuckets"}, inner, key), "\n")
			_, height := m.size()
			body := height - 3 // top bar and the panel borders
			switch {
			case body >= len(notice)+8: // room to breathe
				p.lines = append(append([]string{""}, notice...), "", "")
				p.lines = append(p.lines, ctaLines(inner, false)...)
			case body >= len(notice)+6:
				p.lines = append(append(notice, ""), ctaLines(inner, false)...)
			default:
				p.lines = append(append(notice, ""), ctaLines(inner, true)...)
			}
		case m.errs.get(errBuckets) != nil:
			p.lines = []string{"", "  Could not load buckets. Press r to retry."}
		default:
			p.lines = []string{"", "  No buckets found. Press c to create one, or o to open one by name."}
		}
		return p
	}
	showAccess := false
	for _, b := range m.items {
		if _, plain := m.bucketAccessCell(b); plain != "" {
			showAccess = true
		}
	}
	const regionWidth, accessWidth = 14, 14
	room := inner - 2 - regionWidth - 2
	if showAccess {
		room -= accessWidth + 2
	}
	longest := 24
	for _, b := range m.items {
		longest = max(longest, ansi.StringWidth(b.label())+2)
	}
	nameWidth := max(8, min(room, longest))
	header := "  " + pad("NAME", nameWidth) + "  " + pad("REGION", regionWidth)
	if showAccess {
		header += "  ACCESS"
	}
	p.lines = tableHeader(header, inner)
	if m.listDenied {
		p.lines = append([]string{dimStyle.Render(truncate(clean(m.listNote), inner))}, p.lines...)
	}
	rows := m.visibleRows()
	cursor, offset := viewportBounds(m.list.cursor, m.list.offset, len(m.items), rows)
	for i := offset; i < min(len(m.items), offset+rows); i++ {
		b := m.items[i]
		styled, plain := m.bucketAccessCell(b)
		cells := pad(middleTruncate(b.label(), nameWidth), nameWidth) + "  " + pad(clean(b.region), regionWidth)
		if showAccess {
			cells += "  " + plain
		}
		if i == cursor {
			p.lines = append(p.lines, rowSelectedStyle.Render(pad("▸ "+cells, inner)))
			continue
		}
		cells = pad(middleTruncate(b.label(), nameWidth), nameWidth) + "  " + dimStyle.Render(pad(clean(b.region), regionWidth))
		if showAccess {
			cells += "  " + styled
		}
		p.lines = append(p.lines, "  "+cells)
	}
	return p
}

// bucketAccessCell is the bucket list's ACCESS cell, styled and plain: the
// s3m policy level, else the list check's answer, "checking…" while it runs,
// or empty when nothing is known.
func (m bucketsModel) bucketAccessCell(b bucketItem) (styled, plain string) {
	level := clean(b.access)
	if l, ok := m.access.policyLevel(b.name); ok && level == "" {
		level = levelLabel(l)
	}
	v := m.access.view(b.name, "", capListFiles)
	switch {
	case v.checking && level == "":
		return "  " + dimStyle.Render("checking…"), "  checking…"
	case v.entry.state == stateDenied:
		return stateDot(dotBad) + " not permitted", "● not permitted"
	case level != "":
		return stateDot(dotGood) + " " + level, "● " + level
	case v.entry.state == stateAllowed:
		return stateDot(dotGood) + " can list", "● can list"
	}
	return "", ""
}

func (m bucketsModel) fullBucketsOrItems() []bucketItem {
	if m.fullBuckets != nil {
		return m.fullBuckets
	}
	return m.items
}

// bucketInfoPanel describes the focused bucket in a wide terminal.
func (m bucketsModel) bucketInfoPanel() panel {
	p := panel{tabs: []string{"Info"}}
	if m.loading || m.list.cursor < 0 || m.list.cursor >= len(m.items) {
		return p
	}
	b := m.items[m.list.cursor]
	pairs := []kv{{"Region", clean(b.region)}}
	if b.created != "" {
		pairs = append(pairs, kv{"Created", b.created})
	}
	if b.statsKnown {
		pairs = append(pairs, kv{"Objects", formatCount(b.objects)}, kv{"Size", formatSize(b.sizeBytes)})
	}
	if b.access != "" {
		pairs = append(pairs, kv{"Access", clean(b.access)})
	}
	p.lines = append([]string{strongStyle.Render(b.label()), ""}, kvLines(pairs, innerWidth(infoWidth(m.width)))...)
	return p
}

// listShowsInfo reports whether the bucket list has the Info panel: in a
// wide terminal, once there is a bucket to describe.
func (m bucketsModel) listShowsInfo() bool {
	width, _ := m.size()
	return width >= wideWidth && len(m.items) > 0
}

// filesShowInfo reports whether Files has the Info panel: in a wide
// terminal, unless the folder listing was denied. An empty folder still
// describes the folder.
func (m bucketsModel) filesShowInfo() bool {
	width, _ := m.size()
	if width < wideWidth {
		return false
	}
	return len(m.browseItems) > 0 || m.loading || !isDenial(m.errs.get(errBrowse)) || m.filterScope != filterNone
}

func (m bucketsModel) viewList() string {
	width, height := m.size()
	if m.listShowsInfo() {
		info := infoWidth(width)
		return joinColumns(m.listPanel(width-info).render(width-info, height), m.bucketInfoPanel().render(info, height))
	}
	return m.listPanel(width).render(width, height)
}

func (m bucketsModel) viewListDialog() string {
	width, height := m.size()
	base := m
	base.mode = bucketsList
	// The dialog reports its own errors; the backdrop does not repeat them.
	base.errs.clear(withoutKind(m.errorScope(), errBuckets)...)
	backdrop := base.viewList()
	f := popupFrame{title: "Buckets", size: popupMedium, offset: m.dialogOffset, cursor: -1, fit: true}
	switch m.mode {
	case bucketsCreate:
		f.title = "Create bucket"
		f.body = "Name: " + m.nameInput.View() + "\nRegion: " + m.clientRegion() + "\nUse 3-63 lowercase letters, numbers, dots, or hyphens."
		if status := m.statusText(); status != "" {
			f.body += "\n" + status
		}
		f.body += m.dialogNotice(dialogWidth(width, 64))
		f.hints = []keyHint{{"Enter", "continue"}, {"Esc", "cancel"}, {"PgUp/PgDn", "scroll"}}
		if m.partialBucketCreated {
			f.body += "\nThe bucket exists. Inspect Access before retrying setup."
			f.hints = []keyHint{{"Esc", "return and inspect created bucket"}, {"PgUp/PgDn", "scroll"}}
		}
		if m.discard.asking {
			f.status, f.hints = m.discard.status(), discardHints
		}
		return f.render(backdrop, width, height)
	case bucketsConfirmDeleteNonEmpty:
		extra := ""
		if status := m.statusText(); status != "" {
			extra += "\n" + status
		}
		extra += m.dialogNotice(dialogWidth(width, 64))
		return m.confirmSpec().render(m.confirmField, backdrop, width, height, 64, m.dialogOffset, extra)
	case bucketsOpenByName:
		f.title = "Open bucket"
		f.body = m.openInput.View()
		f.hints = []keyHint{{"Enter", "open"}, {"Esc", "cancel"}}
		if m.discard.asking {
			f.status, f.hints = m.discard.status(), discardHints
		}
		switch {
		case m.openResolving:
			f.status = m.spinner.View() + " Finding the bucket's region…"
		case isDenial(m.errs.get(errOpen)):
			f.body += "\n" + noticeBoxHint(noticeTitle, denialLines(m.errs.get(errOpen), ""), innerWidth(dialogWidth(width, 64)), m.detailsKey())
		case m.errs.get(errOpen) != nil:
			for _, line := range strings.Split(wrapWords(errorLine(m.errs.get(errOpen)), innerWidth(dialogWidth(width, 64))), "\n") {
				f.body += "\n" + errorStyle.Render(line)
			}
		}
	}
	return f.render(backdrop, width, height)
}

// viewBucketsUnavailable explains a failed bucket load in the Users bucket
// picker, which cannot open a bucket by name.
func viewBucketsUnavailable(err error) string {
	if deniedListBuckets(err) {
		return "These credentials can't list buckets."
	}
	return "Could not load buckets. Press r to retry."
}

func (m bucketsModel) clientRegion() string {
	if m.client == nil || m.client.Region == "" {
		return "Unknown"
	}
	return m.client.Region
}

// --- Bucket detail ---

func (m bucketsModel) viewDetail() string {
	width, height := m.size()
	if m.list.cursor < 0 || m.list.cursor >= len(m.items) {
		return panel{tabs: []string{"Bucket"}, lines: []string{"No bucket selected. Esc: Back"}}.render(width, height)
	}
	// Tasks open as popups over the screen they started from.
	switch {
	case m.transferReview != nil:
		return m.transferReviewFrame().render(m.detailScreen(), width, height)
	case m.share != nil:
		return m.share.frame(width, height).render(m.detailScreen(), width, height)
	case m.urlUpload != nil:
		return m.urlUpload.frame(width, height).render(m.detailScreen(), width, height)
	case m.showFilePicker:
		return m.filePickerFrame().render(m.detailScreen(), width, height)
	}
	if m.mode != bucketDetail {
		return m.viewDetailDialog()
	}
	out := m.detailScreen()
	switch {
	case m.transferSnap != nil:
		return m.transferProgressFrame().render(out, width, height)
	case m.filePanel != nil:
		return m.viewFilePanel(out)
	case m.uploadChooser:
		return m.viewUploadChooser(out)
	}
	return out
}

// detailScreen is the open bucket's tab, the page under its popups.
func (m bucketsModel) detailScreen() string {
	width, height := m.size()
	if m.bulkDelete.running {
		tabsPanel := panel{tabs: detailTabs, active: m.detailTab}
		tabsPanel.lines = []string{"  " + clean(m.deleteProgress)}
		tabsPanel.status = m.statusText()
		tabsPanel.hints = cancelWaitHints
		return tabsPanel.render(width, height)
	}
	switch m.detailTab {
	case 1:
		return m.accessPanel(width).render(width, height)
	case 2:
		return m.detailsPanel(width).render(width, height)
	}
	if m.filesShowInfo() {
		info := infoWidth(width)
		return joinColumns(m.filesPanel(width-info).render(width-info, height), m.fileInfoPanel(info).render(info, height))
	}
	return m.filesPanel(width).render(width, height)
}

// filePickerFrame is the large popup that picks a local file to upload,
// over the destination folder.
func (m bucketsModel) filePickerFrame() popupFrame {
	width, height := m.size()
	fp := m.filePicker
	fp.width, fp.height = width, height
	return popupFrame{title: clean("Upload to s3://" + m.currentBucketName() + "/" + m.browsePrefix), size: popupLarge,
		lines: fp.lines(popupInner(popupLarge, width)), hints: fp.hints(), keepLast: true, cursor: -1}
}

// inspectFrame is the i popup: the full s3:// path, with c to copy it.
func (m bucketsModel) inspectFrame() popupFrame {
	title := m.inspectTitle
	if title == "" {
		title = "File details"
	}
	body := m.inspectText
	size := popupSmall
	if m.inspectPath != "" {
		size = popupMedium
		body = "Full object path\n" + wrapPath(clean(m.inspectPath), popupInner(popupMedium, m.width))
	}
	if m.inspectNote != "" {
		body += "\n\n" + successStyle.Render(m.inspectNote)
	}
	hints := []keyHint{{"Esc", "close"}}
	if m.inspectPath != "" {
		hints = []keyHint{{"c", "copy"}, {"Esc", "close"}}
	}
	return popupFrame{title: title, size: size, body: body, hints: hints, keepLast: true, offset: m.dialogOffset, cursor: -1}
}

// transferProgressFrame is the small popup over the files while a
// transfer runs.
func (m bucketsModel) transferProgressFrame() popupFrame {
	title := "Downloading"
	if strings.HasPrefix(m.transferLabel, "Uploading") {
		title = "Uploading"
	}
	f := popupFrame{title: title, size: popupSmall, lines: strings.Split(strings.TrimRight(m.renderTransferProgress(), "\n"), "\n"), status: m.statusText(), cursor: -1, keepLast: true,
		hints: []keyHint{{"Esc", "cancel"}}}
	if m.cancelAsk {
		f.status = warningStyle.Render("Cancel the transfer? y/N")
		f.hints = []keyHint{{"y", "cancel transfer"}, {"n", "keep going"}}
	}
	return f
}

func (m bucketsModel) viewDetailDialog() string {
	width, height := m.size()
	b := m.items[m.list.cursor]
	base := m
	base.mode = bucketDetail
	// The dialog reports its own errors; the backdrop does not repeat them.
	base.errs.clear(withoutKind(withoutKind(withoutKind(m.errorScope(), errBrowse), errPrefixes), errUsers)...)
	backdrop := base.viewDetail()
	if m.mode == bucketDetailAddFolder {
		body := "Folder name: " + m.prefixInput.View() + "\nDestination: " + clean("s3://"+b.name+"/"+m.browsePrefix)
		if status := m.statusText(); status != "" {
			body += "\n" + status
		}
		body += m.dialogNotice(dialogWidth(width, 64))
		f := popupFrame{title: "New folder", size: popupMedium, body: body, offset: m.dialogOffset, cursor: -1, fit: true,
			hints: []keyHint{{"Enter", "create folder"}, {"Esc", "cancel"}, {"PgUp/PgDn", "scroll"}}}
		if m.discard.asking {
			f.status, f.hints = m.discard.status(), discardHints
		}
		return f.render(backdrop, width, height)
	}
	extra := ""
	if status := m.statusText(); status != "" {
		extra += "\n" + status
	}
	extra += m.dialogNotice(dialogWidth(width, 64))
	return m.confirmSpec().render(m.confirmField, backdrop, width, height, 64, m.dialogOffset, extra)
}

// confirmSpec is the confirmation the current mode asks for.
func (m bucketsModel) confirmSpec() confirmSpec {
	bucket := m.currentBucketName()
	switch m.mode {
	case bucketsConfirmDeleteNonEmpty:
		name := m.deleteBucket.name
		if name == "" {
			name = bucket
		}
		return confirmSpec{tier: confirm.TypeName, title: "Delete bucket", action: "Delete bucket", want: name, lines: []string{
			"Delete this bucket and everything in it?",
			"  " + clean("s3://"+name),
			"Deletes the bucket and all object versions. This cannot be undone."}}
	case bucketDetailDeleteFolder:
		lines := []string{
			"Delete " + formatCount(m.folderDeleteCnt) + " current " + pluralWord(m.folderDeleteCnt, "object") + " under:",
			"  " + clean("s3://"+bucket+"/"+m.folderDeleteKey),
			"Previous versions may remain. Deletion cannot be undone here."}
		if !m.folderDeleteKnown {
			lines = append(lines, "Public grant status unknown (bucket policy not readable).")
		}
		return confirmSpec{tier: confirm.TypeName, title: "Delete folder", action: "Delete folder", want: folderName(m.folderDeleteKey), lines: lines}
	case bucketDetailDeleteSelection:
		n := len(m.pendingDelete)
		if n == 0 {
			n = len(m.browseSelected)
		}
		return confirmSpec{tier: confirm.TypeName, title: "Delete selection", action: "Delete", want: fmt.Sprintf("delete %d items", n), lines: []string{
			clean(m.confirmAction),
			"In:",
			"  " + clean("s3://"+bucket+"/"+m.browsePrefix),
			"Deletes current objects recursively. Previous versions may remain. This cannot be undone."}}
	case bucketDetailConfirmRemoveUser:
		user := ""
		if idx := m.userIndex(); idx >= 0 && idx < len(m.bucketUsers) {
			user = m.bucketUsers[idx].label()
		}
		return confirmSpec{tier: confirm.TypeYes, title: "Remove access", action: "Remove access", lines: []string{
			"Remove " + user + "'s access to " + clean("s3://"+bucket) + "?",
			"They can be given access again later."}}
	}
	spec := m.pendingConfirm
	if spec.title == "" {
		spec = confirmSpec{tier: confirm.TypeYes, title: "Confirm", action: "Apply", lines: []string{clean(m.confirmAction)}}
	}
	return spec
}

// folderName is the last segment of a folder key, without its slash.
func folderName(key string) string {
	key = strings.TrimSuffix(key, "/")
	return key[strings.LastIndex(key, "/")+1:]
}

// --- Files ---

func (m bucketsModel) filesStatus() string {
	if err := m.errs.get(m.errorScope()...); err != nil {
		return m.statusText()
	}
	if m.cancelling() {
		return m.statusText()
	}
	if m.filterScope == filterFiles {
		return m.filterView(len(m.browseItems), len(m.fullBrowse))
	}
	return clean(m.detailMessage)
}

func (m bucketsModel) filesHints() []keyHint {
	if m.filterActive {
		return []keyHint{{"Enter", "keep results"}, {"Esc", "clear filter"}}
	}
	if !m.loading && len(m.browseItems) == 0 {
		// Nothing to act on: only the folder's own actions.
		return []keyHint{{"u", "upload"}, {"n", "folder"}, {"/", "filter"}, {"?", "commands"}}
	}
	return []keyHint{{"d", "download"}, {"u", "upload"}, {"s", "share"}, {"x", "delete"}, {"n", "folder"}, {"/", "filter"}, {"Space", "select"}, {"i", "path"}, {"?", "commands"}}
}

// browseVisibleRows returns how many file rows fit in the Files panel: its
// body less the location head, the column header and its rule.
func (m bucketsModel) browseVisibleRows() int {
	_, height := m.size()
	return max(1, m.filesChrome(m.filesWidth()).bodyRows(height)-len(m.locationHead("", "", 1))-2)
}

// filesChrome is the Files panel without its body.
func (m bucketsModel) filesChrome(width int) panel {
	return panel{tabs: detailTabs, active: 0, keepLast: true, status: m.filesStatus(), notice: m.statusNotice(width)}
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
	return formatSize(item.Size)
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
		line := "▸ " + mark + pad(name, c.name) + "  " + padRight(size, c.size)
		if c.modified > 0 {
			line += "  " + pad(modified, c.modified)
		}
		return rowSelectedStyle.Render(pad(line, inner))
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
	b := m.items[m.list.cursor]
	inner := innerWidth(width)
	p := m.filesChrome(width)
	p.hints = permittedHints(m.filesHints(), screenIDFiles, m.access, b.name, m.browsePrefix)
	head := m.locationHead(b.name, m.browsePrefix, inner)
	if m.loading {
		p.lines = append(head, m.spinner.View()+" Loading...")
		return p
	}
	p.right = plural(len(m.browseItems), "item")
	if n := len(m.browseSelected); n > 0 {
		p.right = fmt.Sprintf("%d selected · %s", n, p.right)
		if !m.filterActive {
			p.hints = []keyHint{{"", fmt.Sprintf("%d selected", n)}, {"x", "delete selected"}, {"Esc", "clear"}}
		}
	}
	cols := newFileColumns(inner, m.browseItems)
	p.lines = append(head, tableHeader(cols.header(), inner)...)
	if len(m.browseItems) == 0 {
		// No table header over an empty or unlisted folder.
		p.lines = head
		if err := m.errs.get(errBrowse); isDenial(err) && m.filterScope == filterNone {
			p.lines = append(p.lines, noticeLinesHint(noticeTitle, denialLines(err, ""), inner, m.detailsKey())...)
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
	cursor, offset := viewportBounds(m.browse.cursor, m.browse.offset, len(m.browseItems), rows)
	for i := offset; i < min(len(m.browseItems), offset+rows); i++ {
		item := m.browseItems[i]
		p.lines = append(p.lines, cols.row(item, inner, i == cursor, m.browseSelected[item.Key]))
	}
	return p
}

func centre(s string, width int) string {
	return strings.Repeat(" ", max(0, (width-ansi.StringWidth(s))/2)) + s
}

// kvLines is kvBlock with values shortened to fit width.
func kvLines(pairs []kv, width int) []string {
	labelWidth := 0
	for _, p := range pairs {
		labelWidth = max(labelWidth, ansi.StringWidth(p.label))
	}
	room := max(4, width-labelWidth-5)
	fitted := make([]kv, len(pairs))
	for i, p := range pairs {
		value := p.value
		if ansi.StringWidth(ansi.Strip(value)) > room {
			value = middleTruncate(ansi.Strip(value), room)
		}
		fitted[i] = kv{p.label, value}
	}
	return kvBlock(fitted)
}

func (m bucketsModel) fileFacts(item awsClient.BrowseItem) []kv {
	folder := clean(m.browsePrefix)
	if folder == "" {
		folder = "/"
	}
	if item.IsFolder {
		return []kv{{"In", folder}, {"Type", "Folder"}}
	}
	return []kv{{"In", folder}, {"Size", formatSize(item.Size)}, {"Modified", fileModifiedText(item)}}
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
	if m.browse.cursor < 0 || m.browse.cursor >= len(m.browseItems) {
		return m.folderInfoPanel(p, inner)
	}
	item := m.browseItems[m.browse.cursor]
	facts := append(m.fileFacts(item), m.regionFact()...)
	p.lines = append([]string{strongStyle.Render(middleTruncate(itemLabel(item), inner)), ""}, kvLines(facts, inner)...)
	scope := m.browsePrefix
	if item.IsFolder {
		// A focused folder shows its own access, which a focus check fills in.
		scope = item.Key
	}
	if rows := accessRowLines(m.accessRows(m.currentBucketName(), scope), inner); rows != nil {
		p.lines = append(append(p.lines, ""), rows...)
	}
	return p
}

// viewFilePanel draws the panel Enter opens on a file.
func (m bucketsModel) viewFilePanel(backdrop string) string {
	width, height := m.size()
	item := *m.filePanel
	dw := dialogWidth(width, 64)
	facts := []kv{{"Type", "Folder"}}
	if !item.IsFolder {
		facts = []kv{{"Size", formatSize(item.Size)}, {"Modified", fileModifiedText(item)}}
	}
	lines := append([]string{strongStyle.Render(middleTruncate(itemLabel(item), innerWidth(dw))), ""}, kvLines(facts, innerWidth(dw))...)
	lines = append(lines, "", section("Path"), clean("s3://"+m.currentBucketName()+"/"+item.Key))
	if m.filePanelNote != "" {
		lines = append(lines, "", dimStyle.Render(clean(m.filePanelNote)))
	}
	hints := []keyHint{{"d", "download"}, {"s", "share"}, {"x", "delete"}, {"i", "copy path"}, {"Esc", "close"}}
	if item.IsFolder {
		hints = []keyHint{{"x", "delete"}, {"i", "copy path"}, {"Esc", "close"}}
	}
	return popupFrame{title: "File", size: popupMedium, body: strings.Join(lines, "\n"), cursor: -1, fit: true,
		hints: permittedHints(hints, screenIDFiles, m.access, m.currentBucketName(), m.browsePrefix), keepLast: true}.render(backdrop, width, height)
}

// viewUploadChooser draws the u dialog.
func (m bucketsModel) viewUploadChooser(backdrop string) string {
	width, height := m.size()
	b := m.items[m.list.cursor]
	dw := dialogWidth(width, 56)
	choices := []string{"From this computer", "From a URL"}
	lines := []string{dimStyle.Render(middleTruncate(clean("To s3://"+b.name+"/"+m.browsePrefix), innerWidth(dw))), ""}
	for i, c := range choices {
		if i == m.uploadChoice {
			lines = append(lines, rowSelectedStyle.Render(pad("▸ "+c, innerWidth(dw))))
		} else {
			lines = append(lines, "  "+c)
		}
	}
	return popupFrame{title: "Upload", size: popupSmall, body: strings.Join(lines, "\n"), cursor: -1, fit: true,
		hints: []keyHint{{"Tab", "switch"}, {"Enter", "choose"}, {"Esc", "cancel"}}, keepLast: true}.render(backdrop, width, height)
}

// --- Access ---

// accessOrder lists detailCursor values in display order: the bucket row,
// prefixes, then users.
func (m bucketsModel) accessOrder() []int {
	order := []int{0}
	for i := range m.prefixes {
		order = append(order, 1+len(m.bucketUsers)+i)
	}
	for i := range m.bucketUsers {
		order = append(order, 1+i)
	}
	return order
}

// moveAccessCursor applies a navigation key to the Access cursor, in
// display order (see listMove).
func (m *bucketsModel) moveAccessCursor(key string) {
	order := m.accessOrder()
	pos := 0
	for i, v := range order {
		if v == m.detailCursor {
			pos = i
		}
	}
	pos, _ = listMove(key, pos, len(order), m.browseVisibleRows(), true)
	m.detailCursor = order[pos]
}

// usersUnavailable reports whether the IAM user list could not be read.
func (m bucketsModel) usersUnavailable() bool {
	return m.errs.get(errUsers) != nil
}

func deniedIAM(err error) bool {
	if errors.Is(err, awsClient.ErrIAMAccessDenied) {
		return true
	}
	f := awsClient.Explain(err)
	return f != nil && f.Kind == awsClient.KindDenied
}

func (m bucketsModel) accessHints() []keyHint {
	b := m.items[m.list.cursor]
	var hints []gatedHint
	// Enter edits the row under the cursor: a user's permission, or the
	// bucket's or a folder's public access once the policy is known.
	switch {
	case m.cursorSection() == sectionUsers:
		hints = append(hints, gatedHint{keyHint{"Enter", "edit"}, capManageUsers})
	case b.policyKnown:
		hints = append(hints, gatedHint{keyHint{"Enter", "edit"}, capChangePublic})
	}
	if !m.usersUnavailable() && !m.bucketUsersLoading {
		hints = append(hints, gatedHint{keyHint{"a", "add user"}, capManageUsers})
		if len(m.bucketUsers) > 0 {
			hints = append(hints, gatedHint{keyHint{"x", "remove"}, capManageUsers})
		}
	}
	hints = append(hints, gatedHint{keyHint{"Tab", "details"}, capNone}, gatedHint{keyHint{"r", "refresh"}, capNone}, gatedHint{keyHint{"?", "commands"}, capNone})
	return permitted(hints, m.access, b.name, "")
}

// accessLines builds the Access body and the line the cursor is on.
func (m bucketsModel) accessLines(inner int) ([]string, int) {
	b := m.items[m.list.cursor]
	labelWidth := len("Bucket")
	for _, p := range m.prefixes {
		labelWidth = max(labelWidth, ansi.StringWidth(p.label()))
	}
	for _, u := range m.bucketUsers {
		labelWidth = max(labelWidth, ansi.StringWidth(u.label()))
	}
	labelWidth = min(labelWidth, max(8, inner/2))
	cursorLine := 0
	row := func(index int, dot, label, value string) string {
		if index == m.detailCursor {
			plain := "▸ " + ansi.Strip(dot) + " "
			if dot == "" {
				plain = "▸   "
			}
			return rowSelectedStyle.Render(pad(plain+pad(middleTruncate(label, labelWidth), labelWidth)+"   "+ansi.Strip(value), inner))
		}
		lead := "  "
		if dot != "" {
			lead += dot + " "
		} else {
			lead += "  "
		}
		return lead + pad(middleTruncate(label, labelWidth), labelWidth) + "   " + value
	}
	public := false
	lines := []string{section("Public access")}
	indent := func(box []string) []string {
		for i := range box {
			box[i] = "  " + box[i]
		}
		return box
	}
	switch err := m.errs.get(errPrefixes); {
	case isDenial(err):
		lines = append(lines, indent(noticeLinesHint(noticeTitle, denialLines(err, "Public status is shown as unknown."), inner-2, m.detailsKey()))...)
	case !b.policyKnown && m.policyNote != "":
		notice := []string{"The bucket policy isn't readable with this key."}
		if action := policyAction(m.policyNote); action != "" {
			notice = append(notice, "Needs "+action)
		}
		notice = append(notice, "Public status is shown as unknown.")
		lines = append(lines, indent(noticeLines(noticeTitle, notice, inner-2))...)
	}

	// Only public rows carry a dot (amber ◉); private and unknown have none.
	bucketState, bucketText := dotUnknown, ""
	switch {
	case !b.policyKnown && m.policyNote != "":
		bucketText = "Unknown"
	case !b.policyKnown:
		bucketText = "Unknown"
	case b.managedPublic && b.managedCustomised:
		bucketState, bucketText, public = dotPublic, "Public (customised) · s3m grant edited outside s3m", true
	case b.managedPublic:
		bucketState, bucketText, public = dotPublic, "Public · managed public read grant", true
	case b.accessKnown && b.isPublic:
		bucketState, bucketText, public = dotPublic, "Public settings not blocked · no managed public grant", true
	case b.accessKnown:
		bucketText = "Private · public settings blocked · no managed public grant"
	default:
		bucketText = "No managed public grant · public settings unknown"
	}
	if m.detailCursor == 0 {
		cursorLine = len(lines)
	}
	lines = append(lines, row(0, stateDot(bucketState), "Bucket", bucketText))
	for i, p := range m.prefixes {
		index := 1 + len(m.bucketUsers) + i
		state, text := dotUnknown, "Unknown"
		if b.policyKnown {
			text = "Private · no managed public grant"
			switch {
			case p.isPublic && p.customised:
				state, text, public = dotPublic, "Public (customised) · s3m grant edited outside s3m", true
			case p.isPublic:
				state, text, public = dotPublic, "Public · managed public grant", true
			}
		}
		if index == m.detailCursor {
			cursorLine = len(lines)
		}
		lines = append(lines, row(index, stateDot(state), p.label(), text))
	}

	lines = append(lines, "", section("Managed users"))
	switch {
	case m.bucketUsersLoading:
		lines = append(lines, "  "+dimStyle.Render("Loading assigned users..."))
	case m.usersUnavailable():
		err := m.errs.get(errUsers)
		if deniedIAM(err) {
			notice := []string{"Managed users can't be listed with this key.", "Needs iam:ListUsers"}
			if f := awsClient.Explain(err); f != nil && f.Action != "" && f.Action != "iam:ListUsers" {
				notice[1] = "Needs " + f.Action
			}
			lines = append(lines, indent(noticeLines(noticeTitle, notice, inner-2))...)
		} else {
			lines = append(lines, "  "+dimStyle.Render(truncate("Not available — "+errorLine(err), inner-2)))
		}
	case len(m.bucketUsers) == 0:
		lines = append(lines, "  "+dimStyle.Render("No managed users have access. Press a to add one."))
	}
	if !m.bucketUsersLoading {
		for i, u := range m.bucketUsers {
			if 1+i == m.detailCursor {
				cursorLine = len(lines)
			}
			lines = append(lines, row(1+i, "", u.label(), permissionLabel(u.permission)))
		}
	}
	if public {
		lines = append(lines, "", dimStyle.Render("Settings and managed grants do not prove public reachability."))
	}
	return lines, cursorLine
}

// policyAction pulls the IAM action out of a policy note, e.g.
// "s3:GetBucketPolicy".
func policyAction(note string) string {
	open := strings.LastIndex(note, "(")
	closeAt := strings.LastIndex(note, ")")
	if open < 0 || closeAt <= open {
		return ""
	}
	return note[open+1 : closeAt]
}

func (m bucketsModel) accessPanel(width int) panel {
	inner := innerWidth(width)
	p := panel{tabs: detailTabs, active: 1, hints: m.accessHints(), keepLast: true, status: m.statusText(), notice: m.statusNotice(width)}
	lines, cursorLine := m.accessLines(inner)
	head := m.locationHead(m.currentBucketName(), "", inner)
	_, height := m.size()
	rows := p.bodyRows(height) - len(head)
	start := 0
	if cursorLine >= rows {
		start = cursorLine - rows + 1
	}
	p.lines = append(head, lines[start:]...)
	return p
}

// viewAccess renders the Access tab.
func (m bucketsModel) viewAccess() string {
	width, height := m.size()
	return m.accessPanel(width).render(width, height)
}

func (m bucketsModel) viewAccessDialog() string {
	width, height := m.size()
	base := m
	base.mode = bucketDetail
	base.detailTab = 1
	backdrop := base.viewDetail()
	switch {
	case m.mode == bucketDetailPickPerm && m.permFromPicker:
		return m.assignFrame().render(backdrop, width, height)
	case m.mode == bucketDetailPickPerm:
		return m.editPermissionFrame().render(backdrop, width, height)
	default:
		return m.confirmSpec().render(m.confirmField, backdrop, width, height, 56, 0, "")
	}
}

// editPermissionFrame changes a managed user's access from the Access
// tab: the permission choice, with the user's current level.
func (m bucketsModel) editPermissionFrame() popupFrame {
	width, _ := m.size()
	current := model.PermissionLevel("")
	for _, u := range m.bucketUsers {
		if u.username == m.pendingUser {
			current = u.permission
		}
	}
	return popupFrame{title: "Change access", size: popupMedium, keepLast: true, cursor: -1,
		lines: permissionPicker(m.pendingUser, "s3://"+m.currentBucketName(), current, "", popupInner(popupMedium, width)), hints: permissionHints}
}

// viewPickUser draws Assign user over the Access tab.
func (m bucketsModel) viewPickUser() string {
	width, height := m.size()
	base := m
	base.mode = bucketDetail
	base.detailTab = 1
	return m.assignFrame().render(base.viewDetail(), width, height)
}

// pickUserHead is the lines above the user list in the Assign user popup.
func (m bucketsModel) pickUserHead(inner int) []string {
	head := []string{dimStyle.Render(middleTruncate(clean("To s3://"+m.currentBucketName()), inner)), strings.TrimSuffix(m.userPickerFilter.view(len(m.availableUsers), len(m.userPickerSource)), "\n")}
	if err := m.errs.get(errPicker, errOther); err != nil {
		if isDenial(err) {
			head = append(head, noticeLinesHint(noticeTitle, denialLines(err, ""), inner, m.detailsKey())...)
		} else {
			head = append(head, truncate(errorStatus(err, m.detailsKey(), inner), inner))
		}
	}
	return head
}

// pickUserRows is how many users show in the Assign user popup.
func (m bucketsModel) pickUserRows() int {
	width, height := m.size()
	return max(1, bodyRows(popupMedium, width, height, false)-len(m.pickUserHead(popupInner(popupMedium, width))))
}

// assignFrame is Assign user: step 1 picks a user from a filtered list,
// step 2 chooses the permission, in the same popup.
func (m bucketsModel) assignFrame() popupFrame {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	f := popupFrame{title: "Assign user", step: 1, steps: 2, size: popupMedium, keepLast: true, cursor: -1}
	if m.mode == bucketDetailPickPerm {
		f.step = 2
		f.lines = permissionPicker(m.pendingUser, "s3://"+m.currentBucketName(), "", "", inner)
		f.hints = permissionHints
		return f
	}
	lines := m.pickUserHead(inner)
	err := m.errs.get(errPicker, errOther)
	switch {
	case m.loading:
		lines = append(lines, "Loading managed users...")
	case len(m.availableUsers) == 0 && err != nil:
		lines = append(lines, "Managed users could not be loaded. Esc returns to Access.")
	case len(m.availableUsers) == 0:
		lines = append(lines, "No matching users. Clear the filter or refresh Managed users.")
	}
	rows := m.pickUserRows()
	cursor, offset := viewportBounds(m.userPicker.cursor, m.userPicker.offset, len(m.availableUsers), rows)
	for i := offset; i < min(len(m.availableUsers), offset+rows); i++ {
		if i == cursor {
			lines = append(lines, rowSelectedStyle.Render(pad("▸ "+m.availableUsers[i].label(), inner)))
			continue
		}
		lines = append(lines, "  "+m.availableUsers[i].label())
	}
	f.lines = lines
	f.hints = filterHints(m.userPickerFilter)
	if f.hints == nil {
		f.hints = []keyHint{{"Enter", "select"}, {"/", "filter"}, {"Esc", "cancel"}}
	}
	return f
}

// --- Details ---

// statsUnavailable is the one dim line shown when statistics are unknown.
func statsUnavailable(b bucketItem) string {
	if !b.statsChecked {
		return "Statistics loading..."
	}
	if b.statsErr == nil {
		return "Statistics not yet published — CloudWatch reports storage daily"
	}
	f := awsClient.Explain(b.statsErr)
	if f != nil && f.Kind == awsClient.KindDenied {
		action := f.Action
		if action == "" {
			action = "cloudwatch:GetMetricStatistics"
		}
		return "Statistics unavailable — needs " + action
	}
	return "Statistics unavailable — " + errorLine(b.statsErr)
}

// callerUserName is the IAM user name in the caller ARN, or "".
func callerUserName(arn string) string {
	_, rest, ok := strings.Cut(arn, ":user/")
	if !ok {
		return ""
	}
	if slash := strings.LastIndex(rest, "/"); slash >= 0 {
		rest = rest[slash+1:]
	}
	return rest
}

func (m bucketsModel) detailsLines(inner int) []string {
	b := m.items[m.list.cursor]
	bucket := []kv{{"Region", clean(b.region)}}
	if m.client != nil && m.client.Account != "" {
		bucket = append(bucket, kv{"Account", clean(m.client.Account)})
	}
	if b.created != "" {
		bucket = append(bucket, kv{"Created", b.created})
	}
	lines := append([]string{section("Bucket")}, kvLines(bucket, inner)...)
	// Created is only missing on its own when the bucket list is denied.
	if b.created == "" && b.region != "" && m.access.lookup("", "", capListBuckets).state == stateDenied {
		lines = append(lines, indentLines(noticeLines(noticeTitle, []string{"The creation date isn't available with this key.", "Needs s3:ListAllMyBuckets"}, inner-2))...)
	}

	lines = append(lines, "", section("Storage"))
	if b.statsKnown {
		size := formatSize(b.sizeBytes)
		if !b.statsUpdated.IsZero() {
			size += "   " + dimStyle.Render("as of "+b.statsUpdated.Local().Format("2006-01-02"))
		}
		lines = append(lines, kvBlock([]kv{{"Objects", formatCount(b.objects)}, {"Size", size}})...)
		lines = append(lines, "  "+dimStyle.Render("Size counts Standard storage; CloudWatch updates daily."))
	} else if f := awsClient.Explain(b.statsErr); b.statsChecked && f != nil && f.Kind == awsClient.KindDenied {
		action := f.Action
		if action == "" {
			action = "cloudwatch:GetMetricStatistics"
		}
		lines = append(lines, indentLines(noticeLines(noticeTitle, []string{"Storage statistics aren't available with this key.", "Needs " + action, "Object count and size are unknown."}, inner-2))...)
	} else {
		lines = append(lines, "  "+dimStyle.Render(truncate(statsUnavailable(b), inner-2)))
	}

	profile := "default"
	user := ""
	if m.client != nil {
		if m.client.Profile != "" {
			profile = clean(m.client.Profile)
		}
		user = clean(callerUserName(m.client.CallerARN))
	}
	key := []kv{{"Profile", profile}}
	if user != "" {
		key = append(key, kv{"User", user})
	}
	if summary := m.access.summary(b.name, m.browsePrefix); summary.label != "" {
		key = append(key, kv{"Access", summary.label})
	}
	lines = append(lines, "", section("Your key"))
	lines = append(lines, kvLines(key, inner)...)
	if rows := accessRowLines(m.accessRows(b.name, m.browsePrefix), inner); rows != nil {
		lines = append(append(lines, ""), rows...)
	}
	return lines
}

func (m bucketsModel) detailsPanel(width int) panel {
	inner := innerWidth(width)
	p := panel{tabs: detailTabs, active: 2, hints: []keyHint{{"Tab", "files"}, {"r", "refresh"}, {"Esc", "back"}, {"?", "commands"}}, keepLast: true, status: m.statusText(), notice: m.statusNotice(width)}
	lines := m.detailsLines(inner)
	head := m.locationHead(m.currentBucketName(), "", inner)
	_, height := m.size()
	rows := max(1, p.bodyRows(height)-len(head))
	offset := max(0, min(m.dialogOffset, max(0, len(lines)-rows)))
	p.lines = append(head, lines[offset:]...)
	return p
}

// yourAccessCapabilities are the rows of the "Your access" sections.
var yourAccessCapabilities = append(append([]capability{}, bucketCapabilities...), capManageUsers)

// accessRows lists what these credentials may do in bucket under prefix,
// from the session access record: a green dot when allowed, red when not
// permitted, "checking…" while a check runs, and otherwise why it is unknown.
func (m bucketsModel) accessRows(bucket, prefix string) []accessRow {
	if m.access == nil || bucket == "" {
		return nil
	}
	rows := make([]accessRow, 0, len(yourAccessCapabilities))
	for _, c := range yourAccessCapabilities {
		v := m.access.view(bucket, prefix, c)
		row := accessRow{label: c.Label(), note: v.entry.state.String(), short: "?"}
		switch {
		case v.checking:
			row.state, row.note, row.short = dotPending, "checking…", "checking…"
			rows = append(rows, row)
			continue
		case v.entry.state == stateAllowed:
			row.state, row.short = dotGood, "yes"
		case v.entry.state == stateDenied:
			row.state, row.short = dotBad, "no"
		case v.note != "":
			row.note = v.note
		case m.client != nil && !m.client.ProbesEnabled() && probeCapability(c):
			row.note = "unknown (" + noteChecksOff + ")"
		}
		if source := v.entry.describe(); source != "" {
			row.note += " (" + clean(source) + ")"
		}
		rows = append(rows, row)
	}
	return rows
}

// folderInfoPanel describes the current folder when no row is focused, as
// in an empty folder: its name, the item count and what these credentials
// may do there.
func (m bucketsModel) folderInfoPanel(p panel, inner int) panel {
	bucket := clean(m.currentBucketName())
	name, parent := bucket, "s3://"+bucket+"/"
	if trimmed := strings.TrimSuffix(clean(m.browsePrefix), "/"); trimmed != "" {
		name = trimmed[strings.LastIndex(trimmed, "/")+1:] + "/"
		parent = "/" + strings.TrimSuffix(trimmed, strings.TrimSuffix(name, "/"))
	}
	pairs := []kv{{"In", parent}, {"Type", "Folder"}, {"Contains", plural(len(m.browseItems), "item")}}
	pairs = append(pairs, m.regionFact()...)
	p.lines = append([]string{strongStyle.Render(middleTruncate(name, inner)), ""}, kvLines(pairs, inner)...)
	if rows := accessRowLines(m.accessRows(m.currentBucketName(), m.browsePrefix), inner); rows != nil {
		p.lines = append(append(p.lines, ""), rows...)
	}
	return p
}

// statusNotice is the permission notice for an action that just failed with
// a denial, pinned above the bottom border in place of the status line. It
// clears with the error, on the next action or navigation.
func (m bucketsModel) statusNotice(width int) []string {
	err := m.errs.get(m.noticeScope()...)
	if !isDenial(err) {
		return nil
	}
	return noticeLinesHint(noticeTitle, denialLines(err, ""), innerWidth(width), m.detailsKey())
}

// dialogNotice is the same notice inside a dialog dw columns wide, or "".
func (m bucketsModel) dialogNotice(dw int) string {
	err := m.errs.get(m.noticeScope()...)
	if !isDenial(err) {
		return ""
	}
	return "\n" + noticeBoxHint(noticeTitle, denialLines(err, ""), innerWidth(dw), m.detailsKey())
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

// indentLines indents each line two columns, for notices inside a section.
func indentLines(lines []string) []string {
	for i := range lines {
		lines[i] = "  " + lines[i]
	}
	return lines
}

// pluralWord is word or word+"s" for n.
func pluralWord(n int64, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
