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
	old := hostOS
	t.Cleanup(func() { hostOS = old })
	for _, tt := range []struct{ goos, in, want string }{
		{"linux", "~", home},
		{"linux", "~/", home},
		{"linux", "~/Downloads/file.zip", filepath.Join(home, "Downloads", "file.zip")},
		// On Unix, ~\Downloads is a valid relative file name.
		{"linux", `~\Downloads`, `~\Downloads`},
		{"darwin", `~\Downloads`, `~\Downloads`},
		{"windows", `~\Downloads`, filepath.Join(home, "Downloads")},
		{"windows", "~/Downloads", filepath.Join(home, "Downloads")},
		{"linux", "~alice/file", "~alice/file"},
		{"linux", "/tmp/~/file", "/tmp/~/file"},
		{"linux", "relative/file", "relative/file"},
		{"linux", "", ""},
	} {
		hostOS = tt.goos
		if got := expandHome(tt.in); got != tt.want {
			t.Errorf("%s: expandHome(%q) = %q, want %q", tt.goos, tt.in, got, tt.want)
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
	old := hostOS
	t.Cleanup(func() { hostOS = old })
	hostOS = "windows"
	fp := newFilePicker()
	fp, _, _ = fp.update(key("p"))
	fp.pathInput.SetValue(`~\docs`)
	fp, _, _ = fp.update(key("enter"))
	if want := filepath.Join(home, "docs"); fp.path != want {
		t.Fatalf("path = %q, want %q", fp.path, want)
	}
}

func TestWindowsSafeName(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"report.txt", "report.txt"},
		{"a:b*c?d\"e<f>g|h.txt", "a_b_c_d_e_f_g_h.txt"},
		{"tab\there\x00\x1f\x7f.txt", "tab_here___.txt"},
		{"trailing.", "trailing"},
		{"trailing . .", "trailing"},
		{"name ", "name"},
		{"CON", "_CON"},
		{"con", "_con"},
		{"aux.txt", "_aux.txt"},
		{"NUL.tar.gz", "_NUL.tar.gz"},
		{"PRN", "_PRN"},
		{"COM1", "_COM1"},
		{"lpt9.log", "_lpt9.log"},
		{"COM0", "COM0"},
		{"LPT10", "LPT10"},
		{"console", "console"},
		{"COM¹", "_COM¹"},
		{"com².txt", "_com².txt"},
		{"COM³", "_COM³"},
		{"lpt¹.log", "_lpt¹.log"},
		{"LPT²", "_LPT²"},
		{"LPT³.txt", "_LPT³.txt"},
		{"COM⁴", "COM⁴"},
		{"CONIN$", "_CONIN$"},
		{"conout$.txt", "_conout$.txt"},
		{"CONIN", "CONIN"},
		{"CON.", "_CON"},
		{"...", "_"},
		{"", "_"},
		{"résumé.pdf", "résumé.pdf"},
	} {
		if got := windowsSafeName(tt.in); got != tt.want {
			t.Errorf("windowsSafeName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSuggestedDownloadNameByOS(t *testing.T) {
	for _, tt := range []struct{ goos, key, want string }{
		{"windows", "logs/aux.txt", "_aux.txt"},
		{"windows", "logs/12:00?.csv", "12_00_.csv"},
		{"linux", "logs/aux.txt", "aux.txt"},
		{"linux", "logs/12:00?.csv", "12:00?.csv"},
		{"darwin", "logs/CON", "CON"},
		// The visible escape for a hidden character must not become a path
		// separator on Windows.
		{"windows", "logs/a\u202eb.txt", "a_u202eb.txt"},
		{"linux", "logs/a\u202eb.txt", `a\u202eb.txt`},
	} {
		t.Run(tt.goos+" "+tt.key, func(t *testing.T) {
			old := hostOS
			t.Cleanup(func() { hostOS = old })
			hostOS = tt.goos
			m := newBucketsModel(nil)
			setBuckets(&m, []bucketItem{{name: "bucket"}}...)
			openListed(&m)
			m, _ = m.prepareDownload(awsClient.BrowseItem{Name: filepath.Base(tt.key), Key: tt.key})
			if got := filepath.Base(reviewPopup(m).path.Value()); got != tt.want {
				t.Fatalf("suggested %q, want %q", got, tt.want)
			}
		})
	}
}
