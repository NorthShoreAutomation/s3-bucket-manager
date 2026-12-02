package tui

import (
	"fmt"
	"strings"
)

func (m bucketsModel) statusText() string {
	if err := m.errorFor(m.errorScope()...); err != nil {
		return errorStatus(err, m.detailsKey(), m.width)
	}
	if m.cancelling {
		return warningStyle.Render("Cancelling. Waiting for completion...")
	}
	if m.mode == bucketsList {
		return m.message
	}
	return m.detailMessage
}

func (m bucketsModel) filterView(count, total int) string {
	if m.filterScope != "" {
		value := m.filterInput.Value()
		if m.filterActive {
			value = m.filterInput.View()
		}
		return fmt.Sprintf("Filter: %s  (%d of %d)", value, count, total)
	}
	return fmt.Sprintf("%d entries  /: Filter", count)
}

func (m bucketsModel) viewList() string {
	title := "Buckets"
	if m.mode != bucketsList {
		body := ""
		footer := "Enter: Continue  Esc: Cancel"
		switch m.mode {
		case bucketsCreate:
			title = "Create bucket"
			body = "Name: " + m.nameInput.View() + "\nRegion: " + m.clientRegion() + "\nUse 3-63 lowercase letters, numbers, dots, or hyphens.\n" + m.statusText()
			if m.partialBucketCreated {
				body += "\nThe bucket exists. Inspect Access before retrying setup."
				footer = "Esc: Return and inspect created bucket"
			}
		case bucketsTypeDelete, bucketsConfirmDelete, bucketsConfirmDeleteNonEmpty:
			title = "Delete bucket"
			body = "Type the bucket name: " + m.confirmInput.View() + "\nTarget: s3://" + m.currentBucketName() + "\nDeletes the bucket and all object versions. This cannot be undone.\n" + m.statusText()
			footer = "Enter: Delete bucket and contents  Esc: Cancel"
		case bucketsOpenByName:
			title = "Open bucket by name"
			body = "Bucket: " + m.openInput.View() + "\nOpens a bucket these credentials can use, even if they can't list buckets.\n"
			if m.openResolving {
				body += "Finding the bucket's region...\n"
			}
			body += m.statusText()
			footer = "Enter: Open  Esc: Cancel"
		}
		return renderScrollablePanel(title, body, footer, m.width, m.height, m.dialogOffset)
	}
	if m.loading {
		body := "Loading buckets..."
		if m.deleteProgress != "" {
			body = m.deleteProgress
		}
		return renderPanel(title, m.spinner.View()+" "+body+"\n"+m.statusText(), "Esc: Cancel operation  ?: Help", m.width, m.height)
	}
	width := m.width
	if width <= 0 {
		width = 80
	}
	rows := m.visibleRows()
	cursor, offset := viewportBounds(m.cursor, m.offset, len(m.items), rows)
	total := len(m.items)
	if m.filterScope == "buckets" {
		total = len(m.fullBuckets)
	}
	body := ""
	if m.listDenied {
		body += truncate(dimStyle.Render(m.listNote), width) + "\n"
	}
	body += m.filterView(len(m.items), total) + "\n" + truncate(m.statusText(), width) + "\n"
	const levelWidth = 22
	showLevel := false
	for _, b := range m.items {
		showLevel = showLevel || b.level != ""
	}
	nameWidth := max(20, width-18)
	if showLevel {
		nameWidth = max(20, width-18-levelWidth)
	}
	header := pad("  NAME", nameWidth) + " "
	if showLevel {
		header += pad("ACCESS", levelWidth)
	}
	body += header + "REGION\n"
	if len(m.items) == 0 {
		if m.filterScope != "" {
			body += "No matching buckets. Esc clears the filter.\n"
		} else if m.listDenied {
			// The source note already says to press o.
		} else if m.errorFor("buckets") != nil {
			body += "Could not load buckets. Press r to retry.\n"
		} else {
			body += "No buckets found. Press c to create one, or r to retry.\n"
		}
	}
	for i := offset; i < min(len(m.items), offset+rows); i++ {
		b := m.items[i]
		marker := "  "
		if i == cursor {
			marker = "> "
		}
		row := pad(marker+b.name, nameWidth) + " "
		if showLevel {
			row += pad(b.level, levelWidth)
		}
		row += b.region
		if i == cursor {
			row = rowSelectedStyle.Render(truncate(row, width))
		}
		body += row + "\n"
	}
	if len(m.items) > 0 {
		body += "Selected: " + m.items[cursor].name
	}
	footer := "Enter: Open  o: Open by name  /: Filter  c: Create  d: Delete  u: Users  ?: Help"
	if m.filterActive {
		footer = "Type to filter  Enter: Keep results  Esc: Clear"
	}
	return renderPanel(title, body, footer, width, m.height)
}

func (m bucketsModel) clientRegion() string {
	if m.client == nil || m.client.Region == "" {
		return "Unknown"
	}
	return m.client.Region
}

func (m bucketsModel) viewDetail() string {
	if m.cursor < 0 || m.cursor >= len(m.items) {
		return "No bucket selected. Esc: Back"
	}
	width := m.width
	if width <= 0 {
		width = 80
	}
	b := m.items[m.cursor]
	tabs := []string{"Files", "Access", "Details"}
	for i := range tabs {
		if i == m.detailTab {
			tabs[i] = "[" + tabs[i] + "]"
		}
	}
	title := fmt.Sprintf("%s  %s", b.name, strings.Join(tabs, "  "))
	if m.transferReview != nil {
		return m.viewTransferReview()
	}
	if m.share != nil {
		return m.share.View(width, m.height)
	}
	if m.urlUpload != nil {
		return fitTerminal(m.urlUpload.View(), width, m.height)
	}
	if m.showFilePicker {
		return renderPanel("Upload to s3://"+b.name+"/"+m.browsePrefix, m.filePicker.view(width), "", width, m.height)
	}
	if m.mode != bucketDetail {
		body := ""
		footer := "Enter: Apply  Esc: Cancel"
		switch m.mode {
		case bucketDetailAddPrefix, bucketDetailAddFolder:
			body = "Folder name: " + m.prefixInput.View() + "\nDestination: s3://" + b.name + "/" + m.browsePrefix
			footer = "Enter: Create folder  Esc: Cancel"
		case bucketDetailConfirm:
			body = "Type yes to apply: " + m.confirmInput2.View() + "\n" + m.confirmAction
		case bucketDetailDeleteFolder:
			body = "Type delete: " + m.deleteInput.View() + fmt.Sprintf("\nDelete %d current objects under s3://%s/%s?", m.folderDeleteCnt, b.name, m.folderDeleteKey) + "\nPrevious versions may remain. Deletion cannot be undone here."
			if !m.folderDeleteKnown {
				body += "\nPublic grant status unknown (bucket policy not readable)."
			}
		case bucketDetailDeleteSelection:
			body = "Type delete: " + m.deleteInput.View() + "\n" + m.confirmAction + "\nDestination: s3://" + b.name + "/" + m.browsePrefix + "\nDeletes current objects recursively. Previous versions may remain."
		}
		return renderScrollablePanel(title, body+"\n"+m.statusText(), footer+"  PgUp/PgDn: Scroll", width, m.height, m.dialogOffset)
	}
	if m.transferSnap != nil {
		return renderPanel(title, m.renderTransferProgress()+"\n"+m.statusText(), "Esc / Ctrl+C: Cancel and wait", width, m.height)
	}
	if m.bulkDeleting {
		return renderPanel(title, m.deleteProgress+"\n"+m.statusText(), "Esc / Ctrl+C: Cancel and wait", width, m.height)
	}
	if m.detailTab == 2 {
		stats := "Unknown"
		if b.statsKnown {
			stats = fmt.Sprintf("%s objects, %s", formatCount(b.objects), formatSize(b.sizeBytes))
		}
		created := b.created
		if created == "" {
			created = "Unknown"
		}
		if !b.statsKnown && b.statsNote != "" {
			stats = b.statsNote
		}
		asOf := "Unknown"
		if !b.statsUpdated.IsZero() {
			asOf = b.statsUpdated.Local().Format("2006-01-02 15:04 MST")
		}
		body := ""
		if status := m.statusText(); status != "" {
			body = truncate(status, width) + "\n"
		}
		body += fmt.Sprintf("Region: %s\nCreated: %s\nDaily CloudWatch statistics: %s\nSize covers Standard storage only.\nSamples as of: %s\nStatistics can lag behind recent changes.\n", b.region, created, stats, asOf)
		body += m.viewYourAccess(b.name, m.browsePrefix, width)
		return renderScrollablePanel(title, body, "Tab: Next view  r: Refresh  PgDn: More  Esc: Back", width, m.height, m.dialogOffset)
	}
	if m.detailTab == 1 {
		return m.viewAccess(title, width)
	}
	if m.loading {
		return renderPanel(title, m.spinner.View()+" Loading s3://"+b.name+"/"+m.browsePrefix+"\n"+m.statusText(), "Esc: Back  Tab: Access", width, m.height)
	}
	total := len(m.browseItems)
	if m.filterScope == "files" {
		total = len(m.fullBrowse)
	}
	body := breadcrumbStyle.PaddingLeft(0).Render(truncate("Location: s3://"+b.name+"/"+m.browsePrefix, width)) + "\n"
	body += truncate(m.filterView(len(m.browseItems), total)+fmt.Sprintf("  Checked: %d", len(m.browseSelected)), width) + "\n"
	if status := m.statusText(); status != "" {
		body += truncate(status, width) + "\n"
	}
	rows := m.browseVisibleRows()
	cursor, offset := viewportBounds(m.browseCursor, m.browseOffset, len(m.browseItems), rows)
	const sizeWidth = 12
	nameWidth := max(12, width-sizeWidth-2)
	body += separator(width) + "\n"
	body += tableHeaderStyle.Render(pad("      NAME", nameWidth)+"  "+padRight("SIZE / TYPE", sizeWidth)) + "\n"
	if len(m.browseItems) == 0 {
		if m.filterScope != "" {
			body += "No matches. Esc clears the filter.\n"
		} else if m.errorFor("browse") != nil {
			body += "This folder could not be listed. Press r to retry.\n"
		} else {
			body += "This folder is empty. Press p to upload or n for a folder.\n"
		}
	}
	for i := offset; i < min(len(m.browseItems), offset+rows); i++ {
		item := m.browseItems[i]
		marker := "  "
		if i == cursor {
			marker = "> "
		}
		check := "[ ] "
		if m.browseSelected[item.Key] {
			check = "[x] "
		}
		size := formatSize(item.Size)
		if item.IsFolder {
			size = "Folder"
		}
		row := pad(marker+check+item.Name, nameWidth) + "  " + padRight(size, sizeWidth)
		if i == cursor {
			row = rowSelectedStyle.Render(truncate(row, width))
		} else {
			row = rowStyle.Render(row)
		}
		body += row + "\n"
	}
	body += separator(width) + "\n"
	if len(m.browseItems) > 0 {
		position := fmt.Sprintf("%d / %d", cursor+1, len(m.browseItems))
		body += dimStyle.Render(pad("Focus: "+m.browseItems[cursor].Name, max(1, width-len(position)-2)) + "  " + position)
	} else {
		body += dimStyle.Render("Focus: No file or folder")
	}
	footer := "Enter: Open  /: Filter  Space: Select  m: Actions"
	if width >= 80 {
		footer += "  i: Full path  Tab: Access"
	}
	if m.filterActive {
		footer = "Type to filter  Enter: Keep results  Esc: Clear"
	}
	// Keep list boundaries, focused-file context, and actions visible together.
	return fitTerminal(titleStyle.Render(truncate(title, width))+"\n"+separator(width)+"\n"+body+"\n"+helpStyle.Render(footer), width, m.height)
}

func (m bucketsModel) viewAccess(title string, width int) string {
	b := m.items[m.cursor]
	access := "Unknown"
	if b.accessKnown {
		access = "Public settings not fully blocked"
		if !b.isPublic {
			access = "Public access blocked"
		}
	}
	grant := "Unknown"
	if b.policyKnown {
		grant = "No managed public read grant"
		if b.managedPublic {
			grant = "Managed public read grant"
		}
	}
	entries := []string{"Bucket: " + access + "; " + grant}
	for _, u := range m.bucketUsers {
		entries = append(entries, u.username+"  "+string(u.permission))
	}
	for _, p := range m.prefixes {
		label := "Unknown"
		if b.policyKnown {
			label = "No managed public grant"
			if p.isPublic {
				label = "Managed public grant"
			}
		}
		entries = append(entries, p.prefix+"  "+label)
	}
	_, offset := viewportBounds(m.detailCursor, m.accessOffset, len(entries), max(1, m.height-9))
	body := "Settings and managed grants do not prove public reachability.\n" + m.statusText() + "\n"
	if !b.policyKnown && m.policyNote != "" {
		body += m.policyNote + "\n"
	}
	if m.bucketUsersLoading {
		body += "Loading assigned users...\n"
	}
	// The status line shows only the latest Access error; keep a failed
	// user listing visible beside another one.
	if kind, _ := m.latestError(m.errorScope()...); kind != "users" && m.errorFor("users") != nil {
		err := m.errorFor("users")
		body += truncate(errorLine(err), width) + "\n"
	}
	for i := offset; i < min(len(entries), offset+max(1, m.height-9)); i++ {
		marker := "  "
		if i == m.detailCursor {
			marker = "> "
		}
		body += marker + entries[i] + "\n"
	}
	return renderPanel(title, body, "Enter: Review edit  a: Add user  d: Remove  Tab: Details", width, m.height)
}

// yourAccessCapabilities are the rows of the Details "Your access" section.
var yourAccessCapabilities = append(append([]capability{}, bucketCapabilities...), capManageUsers)

// viewYourAccess lists what the credentials may do in the bucket, with the
// state and where it was learned, for the Details tab.
func (m bucketsModel) viewYourAccess(bucket, prefix string, width int) string {
	heading := "Your access with these credentials"
	if prefix != "" {
		heading += " in " + prefix
	}
	s := "\n" + truncate(heading, width) + "\n"
	for _, c := range yourAccessCapabilities {
		e := m.access.Lookup(bucket, prefix, c)
		row := "  " + pad(c.Label(), 21) + " " + pad(e.state.String(), 16)
		if source := e.describe(); source != "" {
			row += "(" + source + ")"
		}
		if e.state == stateDenied {
			row = warningStyle.Render(row)
		}
		s += truncate(strings.TrimRight(row, " "), width) + "\n"
	}
	return s + truncate(`"Not checked yet" means s3m learns it the first time you try.`, width) + "\n"
}
