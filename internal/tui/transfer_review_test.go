package tui

import (
	"os"
	"path/filepath"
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
	m, cmd := m.updateTransferReview(key("enter"))
	if cmd != nil || !reviewPopup(m).exists || m.transfer.snap != nil {
		t.Fatal("existing path did not stop for consent")
	}
	m, cmd = m.updateTransferReview(key("enter"))
	if cmd != nil || m.transfer.snap != nil {
		t.Fatal("Enter approved an overwrite")
	}
	m, _ = m.updateTransferReview(key("esc"))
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
	m, _ = m.updateTransferChecked(transferCheckedMsg{id: reviewPopup(m).id, err: os.ErrPermission})
	m, cmd := m.updateTransferReview(key("enter"))
	if cmd != nil || m.transfer.snap != nil || reviewPopup(m).source != "/local/report.txt" {
		t.Fatal("unknown destination allowed mutation or lost source")
	}
}
