package aws

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

type conditionalS3 struct {
	mockS3
	put      *s3.PutObjectInput
	complete *s3.CompleteMultipartUploadInput
}

func (m *conditionalS3) PutObject(_ context.Context, p *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	m.put = p
	_, _ = io.Copy(io.Discard, p.Body)
	return &s3.PutObjectOutput{}, nil
}
func (m *conditionalS3) CompleteMultipartUpload(_ context.Context, p *s3.CompleteMultipartUploadInput, _ ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error) {
	m.complete = p
	return &s3.CompleteMultipartUploadOutput{}, nil
}
func TestUploadStreamConditional(t *testing.T) {
	for _, multipart := range []bool{false, true} {
		for _, existing := range []bool{false, true} {
			t.Run(strings.Join([]string{map[bool]string{false: "single", true: "multipart"}[multipart], map[bool]string{false: "new", true: "existing"}[existing]}, "/"), func(t *testing.T) {
				m := &conditionalS3{}
				c := &Client{S3: m}
				data := []byte("body")
				if multipart {
					data = bytes.Repeat([]byte("x"), 6<<20)
				}
				var condition *string
				if existing {
					condition = sdkaws.String("\"old-etag\"")
				}
				if err := c.UploadStreamConditional(context.Background(), "bucket", "key", "", bytes.NewReader(data), 5<<20, 1, condition); err != nil {
					t.Fatal(err)
				}
				var match, none *string
				if multipart {
					if m.complete == nil {
						t.Fatal("missing multipart completion")
					}
					match, none = m.complete.IfMatch, m.complete.IfNoneMatch
				} else {
					if m.put == nil {
						t.Fatal("missing put")
					}
					match, none = m.put.IfMatch, m.put.IfNoneMatch
				}
				if existing {
					if sdkaws.ToString(match) != "\"old-etag\"" || none != nil {
						t.Fatalf("wrong existing condition: %v %v", match, none)
					}
				} else if sdkaws.ToString(none) != "*" || match != nil {
					t.Fatalf("missing no-overwrite condition: %v %v", match, none)
				}
			})
		}
	}
}
func TestObjectWriteCondition(t *testing.T) {
	for _, tt := range []struct {
		name    string
		out     *s3.HeadObjectOutput
		err     error
		want    string
		wantErr bool
	}{{"absent", nil, &smithy.GenericAPIError{Code: "NotFound"}, "", false}, {"denied", nil, &smithy.GenericAPIError{Code: "AccessDenied"}, "", true}, {"exists", &s3.HeadObjectOutput{ETag: sdkaws.String("tag")}, nil, "tag", false}, {"unknown etag", &s3.HeadObjectOutput{}, nil, "", true}} {
		t.Run(tt.name, func(t *testing.T) {
			c := &Client{S3: &mockS3{headObjectOutput: tt.out, headObjectErr: tt.err}}
			got, err := c.ObjectWriteCondition(context.Background(), "b", "k", "")
			if (err != nil) != tt.wantErr || sdkaws.ToString(got) != tt.want {
				t.Fatalf("condition=%v err=%v", got, err)
			}
		})
	}
}

// A key that may PutObject but not GetObject (or lacks ListBucket, so a
// missing object reads as 403) cannot check the destination. That is a typed
// "unverifiable" result, not a fatal error; other failures stay fatal.
func TestObjectWriteConditionUnverifiable(t *testing.T) {
	for _, tt := range []struct {
		name         string
		err          error
		wantErr      bool
		unverifiable bool
	}{
		{"forbidden head", sdkErr("S3", "HeadObject", 403, "Forbidden", ""), true, true},
		{"body-less 403", sdkErr("S3", "HeadObject", 403, "", ""), true, true},
		{"access denied", sdkErr("S3", "HeadObject", 403, "AccessDenied", "Access Denied"), true, true},
		{"not found", sdkErr("S3", "HeadObject", 404, "NotFound", ""), false, false},
		{"server error", sdkErr("S3", "HeadObject", 500, "InternalError", ""), true, false},
		{"expired credentials", sdkErr("S3", "HeadObject", 400, "ExpiredToken", ""), true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &Client{S3: &mockS3{headObjectErr: tt.err}}
			got, err := c.ObjectWriteCondition(context.Background(), "b", "k", "")
			if got != nil {
				t.Fatalf("condition = %q, want nil", *got)
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if errors.Is(err, ErrDestinationUnverifiable) != tt.unverifiable {
				t.Fatalf("unverifiable = %v, want %v (err %v)", !tt.unverifiable, tt.unverifiable, err)
			}
			if tt.unverifiable {
				if !errors.Is(err, tt.err) {
					t.Fatal("unverifiable result lost the original error")
				}
				if got := Explain(err).Action; got != "s3:GetObject" {
					t.Fatalf("Action = %q, want the missing permission named", got)
				}
			}
		})
	}
}
func TestWriteDownloadSafely(t *testing.T) {
	for _, scenario := range []string{"complete", "existing", "failure", "cancelled", "late conflict", "overwrite", "changed overwrite"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			dst := filepath.Join(dir, "file")
			overwrite := scenario == "overwrite" || scenario == "changed overwrite"
			if scenario == "existing" || overwrite {
				if err := os.WriteFile(dst, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			called := false
			n, err := WriteDownloadSafely(ctx, dst, overwrite, func(w io.WriterAt) (int64, error) {
				called = true
				_, e := w.WriteAt([]byte("new content"), 0)
				if e != nil {
					return 0, e
				}
				switch scenario {
				case "failure":
					return 0, errors.New("network failed")
				case "cancelled":
					cancel()
				case "late conflict":
					_ = os.WriteFile(dst, []byte("original"), 0600)
				case "changed overwrite":
					_ = os.WriteFile(dst, []byte("changed"), 0600)
				}
				return 11, nil
			})
			success := scenario == "complete" || scenario == "overwrite"
			if (err == nil) != success {
				t.Fatalf("n=%d err=%v", n, err)
			}
			if scenario == "existing" && called {
				t.Fatal("download started despite conflict")
			}
			data, readErr := os.ReadFile(dst)
			if success && string(data) != "new content" {
				t.Fatalf("published %q", data)
			}
			if (scenario == "existing" || scenario == "late conflict") && string(data) != "original" {
				t.Fatalf("replaced conflict: %q", data)
			}
			if scenario == "changed overwrite" && string(data) != "changed" {
				t.Fatalf("replaced changed destination %q", data)
			}
			if (scenario == "failure" || scenario == "cancelled") && !os.IsNotExist(readErr) {
				t.Fatal("published incomplete output")
			}
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".s3m-download-") {
					t.Fatal("temporary output leaked")
				}
			}
		})
	}
}

type cancelledMultipartS3 struct {
	mockS3
	cancel        context.CancelFunc
	cleanupCalled bool
	cleanupErr    error
}

func (m *cancelledMultipartS3) UploadPart(ctx context.Context, p *s3.UploadPartInput, _ ...func(*s3.Options)) (*s3.UploadPartOutput, error) {
	m.cancel()
	return nil, ctx.Err()
}
func (m *cancelledMultipartS3) AbortMultipartUpload(ctx context.Context, p *s3.AbortMultipartUploadInput, _ ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error) {
	if ctx.Err() == nil {
		m.cleanupCalled = true
		return nil, m.cleanupErr
	}
	return nil, ctx.Err()
}
func TestCancelledMultipartUsesUncancelledCleanup(t *testing.T) {
	for _, cleanupFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "cleanup succeeds", true: "cleanup fails"}[cleanupFails], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m := &cancelledMultipartS3{cancel: cancel}
			if cleanupFails {
				m.cleanupErr = errors.New("cleanup denied")
			}
			c := &Client{S3: m}
			err := c.UploadStreamConditional(ctx, "bucket", "key", "", bytes.NewReader(bytes.Repeat([]byte("x"), 6<<20)), 5<<20, 1, nil)
			if !errors.Is(err, context.Canceled) || !m.cleanupCalled {
				t.Fatalf("missing cleanup or cancellation: %v, cleanup %v", err, m.cleanupCalled)
			}
			if cleanupFails && !strings.Contains(err.Error(), "cleanup failed") {
				t.Fatalf("lost cleanup failure: %v", err)
			}
		})
	}
}

// TestWriteDownloadSafelyLinkFallback covers file systems without hard links
// (FAT32, exFAT, some network mounts): a new download must still publish, by
// exclusive create and copy, and must never replace a file that appeared.
func TestWriteDownloadSafelyLinkFallback(t *testing.T) {
	for _, tt := range []struct {
		name     string
		linkErr  error
		conflict bool
		copyErr  error
		success  bool
	}{
		{name: "EPERM", linkErr: syscall.EPERM, success: true},
		{name: "ENOTSUP", linkErr: syscall.ENOTSUP, success: true},
		{name: "EOPNOTSUPP", linkErr: syscall.EOPNOTSUPP, success: true},
		{name: "EXDEV", linkErr: syscall.EXDEV, success: true},
		{name: "ENOSYS", linkErr: syscall.ENOSYS, success: true},
		{name: "unsupported", linkErr: errors.ErrUnsupported, success: true},
		{name: "other error", linkErr: syscall.EIO},
		{name: "late conflict", linkErr: syscall.EPERM, conflict: true},
		{name: "copy error", linkErr: syscall.EPERM, copyErr: errors.New("disk full")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			oldLink, oldCopy := linkFile, copyFile
			t.Cleanup(func() { linkFile, copyFile = oldLink, oldCopy })
			linkFile = func(oldname, newname string) error {
				return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: tt.linkErr}
			}
			if tt.copyErr != nil {
				copyFile = func(dst io.Writer, src io.Reader) (int64, error) {
					_, _ = io.CopyN(dst, src, 3)
					return 3, tt.copyErr
				}
			}
			dir := t.TempDir()
			dst := filepath.Join(dir, "file")
			n, err := WriteDownloadSafely(context.Background(), dst, false, func(w io.WriterAt) (int64, error) {
				if _, e := w.WriteAt([]byte("new content"), 0); e != nil {
					return 0, e
				}
				if tt.conflict {
					_ = os.WriteFile(dst, []byte("original"), 0600)
				}
				return 11, nil
			})
			if (err == nil) != tt.success {
				t.Fatalf("n=%d err=%v", n, err)
			}
			data, readErr := os.ReadFile(dst)
			switch {
			case tt.success:
				if string(data) != "new content" {
					t.Fatalf("published %q", data)
				}
				if info, _ := os.Stat(dst); runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
					t.Fatalf("mode %v, want 0600", info.Mode().Perm())
				}
			case tt.conflict:
				if string(data) != "original" {
					t.Fatalf("replaced conflict: %q", data)
				}
				if !errors.Is(err, os.ErrExist) {
					t.Fatalf("err = %v, want ErrExist", err)
				}
			default:
				if !os.IsNotExist(readErr) {
					t.Fatalf("left output behind: %q", data)
				}
			}
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".s3m-download-") {
					t.Fatal("temporary output leaked")
				}
			}
		})
	}
}

// TestWriteDownloadSafelyFallbackPartialFile pins down that the fallback is not
// atomic: the destination is visible while the copy runs, and a failed copy
// removes it.
func TestWriteDownloadSafelyFallbackPartialFile(t *testing.T) {
	oldLink, oldCopy := linkFile, copyFile
	t.Cleanup(func() { linkFile, copyFile = oldLink, oldCopy })
	linkFile = func(oldname, newname string) error {
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EPERM}
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "file")
	visible := false
	copyFile = func(w io.Writer, r io.Reader) (int64, error) {
		n, _ := io.CopyN(w, r, 3)
		_, statErr := os.Stat(dst)
		visible = statErr == nil
		return n, errors.New("disk full")
	}
	_, err := WriteDownloadSafely(context.Background(), dst, false, func(w io.WriterAt) (int64, error) {
		n, e := w.WriteAt([]byte("new content"), 0)
		return int64(n), e
	})
	if err == nil {
		t.Fatal("copy failure was not reported")
	}
	if !visible {
		t.Fatal("expected the partial destination to be visible during the copy")
	}
	if _, statErr := os.Lstat(dst); !os.IsNotExist(statErr) {
		t.Fatalf("partial destination left behind: %v", statErr)
	}
}
