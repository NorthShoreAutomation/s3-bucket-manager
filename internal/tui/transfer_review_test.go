package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

func TestDownloadReviewDoesNotWriteOrReplaceBeforeConsent(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(dest, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	m := newBucketsModel(nil)
	setBuckets(&m, []bucketItem{{name: "bucket"}}...)
	openListed(&m)
	m, _ = m.prepareDownload(awsClient.BrowseItem{Name: "report.txt", Key: "report.txt"})
	reviewPopup(m).path.SetValue(dest)
	m, cmd := m.updateContent(key("enter"))
	if cmd != nil || !reviewPopup(m).exists || m.transfer.snap != nil {
		t.Fatal("existing path did not stop for consent")
	}
	m, cmd = m.updateContent(key("enter"))
	if cmd != nil || m.transfer.snap != nil {
		t.Fatal("Enter approved an overwrite")
	}
	m, _ = m.updateContent(key("esc"))
	if reviewPopup(m) != nil {
		t.Fatal("cancel did not close preview")
	}
	data, err := os.ReadFile(dest)
	if err != nil || string(data) != "keep" {
		t.Fatal("review changed original")
	}
}

func TestUploadCheckFailurePreservesSourceAndCannotStart(t *testing.T) {
	m := newBucketsModel(nil)
	setBuckets(&m, []bucketItem{{name: "bucket"}}...)
	openListed(&m)
	m, _ = m.prepareLocalUpload("/local/report.txt")
	m, _ = m.updateContent(transferCheckedMsg{id: reviewPopup(m).id, err: os.ErrPermission})
	m, cmd := m.updateContent(key("enter"))
	if cmd != nil || m.transfer.snap != nil || reviewPopup(m).source != "/local/report.txt" {
		t.Fatal("unknown destination allowed mutation or lost source")
	}
}

// A finished upload forgets the transfer: no progress popup stays, and a
// later failure cannot reopen its review.
func TestUploadDoneEndsTheTransfer(t *testing.T) {
	m := newBucketsModel(nil)
	setBuckets(&m, []bucketItem{{name: "bucket"}}...)
	openListed(&m)
	_, id := m.transfer.start()
	m.transfer.snap = newProgressFeed(transferProgress{total: 4})
	m.transfer.label = "Uploading report.txt"
	m.transfer.failedReview = &transferReview{name: "report.txt"}
	m, _ = m.update(uploadDoneMsg{filename: "report.txt", task: id})
	if m.transfer.active() || m.transfer.running || m.transfer.failedReview != nil || m.transfer.label != "" {
		t.Fatalf("upload done left the transfer: %+v", m.transfer)
	}
	if !strings.Contains(m.detailMessage, "Uploaded report.txt") {
		t.Fatalf("message %q", m.detailMessage)
	}
}
