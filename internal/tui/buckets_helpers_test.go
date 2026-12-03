package tui

import (
	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// Helpers for the bucket and file tests. They say what a test means ("open
// the bucket", "go to the Access tab", "the open popup") rather than which
// fields hold it, so a change to how bucketsModel keeps that state is one
// edit here.

// openListed opens the bucket under the list cursor, as Enter on the list
// would, without loading anything.
func openListed(m *bucketsModel) {
	m.mode = bucketDetail
	if m.list.cursor >= 0 && m.list.cursor < len(m.items) {
		m.open.bucket = m.items[m.list.cursor]
	}
}

// openTestBucket lists item, unless a bucket of that name is listed, and
// opens it.
func openTestBucket(m *bucketsModel, item bucketItem) {
	for i, b := range m.items {
		if b.name == item.name {
			m.list.cursor = i
			openListed(m)
			return
		}
	}
	setBuckets(m, append(m.items, item)...)
	m.list.cursor = len(m.items) - 1
	openListed(m)
}

// goToTab shows tab (0 Files, 1 Access, 2 Details) of the open bucket.
func goToTab(m *bucketsModel, tab int) {
	m.open.tab = tab
}

// reviewPopup is the open upload or download review, or nil.
func reviewPopup(m bucketsModel) *transferReview { r, _ := m.popup.(*transferReview); return r }

// sharePopup is the open share dialog, or nil.
func sharePopup(m bucketsModel) *shareModel { s, _ := m.popup.(*shareModel); return s }

// urlUploadPopup is the open URL upload, or nil.
func urlUploadPopup(m bucketsModel) *urlUploadModel { return m.activeURLUpload() }

// filePanelItem is the item the open file panel shows, or nil.
func filePanelItem(m bucketsModel) *awsClient.BrowseItem {
	if p, ok := m.popup.(*filePanel); ok {
		return &p.item
	}
	return nil
}

// uploadChooserOpen reports whether the u dialog is open.
func uploadChooserOpen(m bucketsModel) bool { _, ok := m.popup.(*uploadChooser); return ok }

// uploadChoice is the u dialog's choice: 0 local, 1 URL.
func uploadChoice(m bucketsModel) int {
	if c, ok := m.popup.(*uploadChooser); ok {
		return c.choice
	}
	return -1
}

// pickerOpen reports whether the local file picker is open.
func pickerOpen(m bucketsModel) bool { _, ok := m.popup.(*localPicker); return ok }

// openPicker opens the local file picker on fp, as u then Enter would.
func openPicker(m *bucketsModel, fp filePickerModel) {
	m.popup = &localPicker{picker: fp, destination: "s3://" + m.currentBucketName() + "/" + m.files.prefix}
}

// openItem is the open bucket, for a test to change what is known about it.
func openItem(m *bucketsModel) *bucketItem { return &m.open.bucket }

// enterMode puts m in mode. A confirmation mode is opened the way its key
// opens it, from what m holds: the bucket under the list cursor, the folder
// plan, the selection, the user under the Access cursor, or the file under
// the Files cursor. Text already typed in the confirmation is kept.
func enterMode(m *bucketsModel, mode bucketsMode) {
	typed := m.confirm.field.input.Value()
	switch mode {
	case bucketsConfirmDeleteNonEmpty:
		m.bulkDelete.bucket = m.cursorItem()
		m.ask(mode, m.deleteBucketSpec(), nil)
	case bucketDetailDeleteFolder:
		m.askDeleteFolder(m.bulkDelete.folder)
	case bucketDetailDeleteSelection:
		m.askDeleteSelection()
	case bucketDetailConfirmRemoveUser:
		m.askRemoveUser()
	case bucketDetailConfirm:
		file := awsClient.BrowseItem{Name: "example.txt", Key: m.files.prefix + "example.txt"}
		if m.files.list.cursor >= 0 && m.files.list.cursor < len(m.files.items) {
			file = m.files.items[m.files.list.cursor]
		}
		m.askDeleteFile(file)
	default:
		m.mode = mode
		return
	}
	m.confirm.field.input.SetValue(typed)
}
