package tui

import (
	"os"
	"path/filepath"
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// sandboxHome points the home directory at a temp dir for this test.
func sandboxHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestExpandHome(t *testing.T) {
	home := sandboxHome(t)
	for _, tt := range []struct{ in, want string }{
		{"~", home},
		{"~/", home},
		{"~/Downloads/file.zip", filepath.Join(home, "Downloads", "file.zip")},
		{`~\Downloads`, filepath.Join(home, "Downloads")},
		{"~alice/file", "~alice/file"},
		{"/tmp/~/file", "/tmp/~/file"},
		{"relative/file", "relative/file"},
		{"", ""},
	} {
		if got := expandHome(tt.in); got != tt.want {
			t.Errorf("expandHome(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestDownloadDestinationExpandsHome(t *testing.T) {
	home := sandboxHome(t)
	if err := os.Mkdir(filepath.Join(home, "Downloads"), 0700); err != nil {
		t.Fatal(err)
	}
	m := newBucketsModel(nil)
	setBuckets(&m, []bucketItem{{name: "bucket"}}...)
	openListed(&m)
	m, _ = m.prepareDownload(awsClient.BrowseItem{Name: "file.zip", Key: "file.zip"})
	reviewPopup(m).path.SetValue("~/Downloads/file.zip")
	m, _ = m.updateContent(key("enter"))
	r := reviewPopup(m)
	if want := filepath.Join(home, "Downloads", "file.zip"); r.path.Value() != want {
		t.Fatalf("destination = %q, want %q", r.path.Value(), want)
	}
	if r.err != nil || !r.checked || r.exists {
		t.Fatalf("review not ready: err=%v checked=%v exists=%v", r.err, r.checked, r.exists)
	}
}

func TestFilePickerPathEntryExpandsBackslashHome(t *testing.T) {
	home := sandboxHome(t)
	if err := os.Mkdir(filepath.Join(home, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	fp := newFilePicker()
	fp, _, _ = fp.update(key("p"))
	fp.pathInput.SetValue(`~\docs`)
	fp, _, _ = fp.update(key("enter"))
	if want := filepath.Join(home, "docs"); fp.path != want {
		t.Fatalf("path = %q, want %q", fp.path, want)
	}
}
