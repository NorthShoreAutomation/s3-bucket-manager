//go:build unix

package tui

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// openWithin fails the test if openRegularFile blocks.
func openWithin(t *testing.T, path string) (*os.File, os.FileInfo, error) {
	t.Helper()
	type result struct {
		f    *os.File
		info os.FileInfo
		err  error
	}
	done := make(chan result, 1)
	go func() {
		f, info, err := openRegularFile(path)
		done <- result{f, info, err}
	}()
	select {
	case r := <-done:
		return r.f, r.info, r.err
	case <-time.After(2 * time.Second):
		t.Fatal("openRegularFile blocked")
		return nil, nil, nil
	}
}

func TestOpenRegularFileRefusesSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("mkfifo unavailable:", err)
	}
	link := filepath.Join(dir, "pipelink")
	if err := os.Symlink("pipe", link); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	for _, path := range []string{fifo, link, dir} {
		f, _, err := openWithin(t, path)
		if f != nil {
			f.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("%s: err = %v, want not a regular file", filepath.Base(path), err)
		}
	}
}

func TestOpenRegularFileReadsRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, info, err := openWithin(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if info.Size() != 7 || !info.Mode().IsRegular() {
		t.Fatalf("info = %v %v", info.Size(), info.Mode())
	}
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "content" {
		t.Fatalf("read %q, %v", data, err)
	}
}

// TestUploadOfFIFOFailsPromptly gives the upload a FIFO directly, as if it
// had been swapped in after the picker listed a regular file.
func TestUploadOfFIFOFailsPromptly(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("mkfifo unavailable:", err)
	}
	m := newBucketsModel(nil)
	setBuckets(&m, []bucketItem{{name: "bucket"}}...)
	openListed(&m)
	_, cmd := m.startReviewedTransfer(&transferReview{upload: true, source: fifo, key: "pipe", name: "pipe", bucket: m.open.bucket})
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatal("transfer did not start")
	}
	done := make(chan tea.Msg, len(batch))
	for _, c := range batch {
		go func() { done <- c() }()
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case msg := <-done:
			if e, ok := msg.(bucketErrorMsg); ok {
				if !strings.Contains(e.err.Error(), "not a regular file") {
					t.Fatalf("err = %v", e.err)
				}
				return
			}
		case <-deadline:
			t.Fatal("upload of a FIFO blocked")
		}
	}
}

// TestUnixFileMode: the file type from fstat maps to the same FileMode type
// bits os.Stat reports.
func TestUnixFileMode(t *testing.T) {
	for _, tt := range []struct {
		name string
		raw  uint32
		want fs.FileMode
	}{
		{"regular", syscall.S_IFREG, 0},
		{"directory", syscall.S_IFDIR, fs.ModeDir},
		{"fifo", syscall.S_IFIFO, fs.ModeNamedPipe},
		{"socket", syscall.S_IFSOCK, fs.ModeSocket},
		{"char device", syscall.S_IFCHR, fs.ModeDevice | fs.ModeCharDevice},
		{"block device", syscall.S_IFBLK, fs.ModeDevice},
		{"symlink", syscall.S_IFLNK, fs.ModeSymlink},
	} {
		if got := unixFileType(tt.raw); got != tt.want {
			t.Errorf("%s: unixFileType(%#o) = %v, want %v", tt.name, tt.raw, got, tt.want)
		}
	}
}
