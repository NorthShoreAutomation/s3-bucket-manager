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
func reviewPopup(m bucketsModel) *transferReview { return m.transferReview }

// sharePopup is the open share dialog, or nil.
func sharePopup(m bucketsModel) *shareModel { return m.share }

// urlUploadPopup is the open URL upload, or nil.
func urlUploadPopup(m bucketsModel) *urlUploadModel { return m.urlUpload }

// filePanelItem is the item the open file panel shows, or nil.
func filePanelItem(m bucketsModel) *awsClient.BrowseItem { return m.filePanel }

// uploadChooserOpen reports whether the u dialog is open.
func uploadChooserOpen(m bucketsModel) bool { return m.uploadChooser }

// pickerOpen reports whether the local file picker is open.
func pickerOpen(m bucketsModel) bool { return m.showFilePicker }

// openItem is the open bucket, for a test to change what is known about it.
func openItem(m *bucketsModel) *bucketItem { return &m.open.bucket }
