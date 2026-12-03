package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/progress"
)

var transferIDs atomic.Uint64

type transferReview struct {
	id                       uint64
	upload                   bool
	source, key, name        string
	path                     textinput.Model
	editing, checked, exists bool
	condition                *string
	err                      error
	// unverifiable is set when the credentials may not read the destination.
	// The upload then sends If-None-Match: * (nil condition), so S3 refuses
	// rather than overwrites an object that already exists.
	unverifiable bool
	denial       string // why the destination could not be checked
	// overwrite is the typed "yes" an existing destination needs.
	overwrite confirmField
}

// overwriteSpec is the confirmation for replacing an existing destination,
// upload or download: it needs "yes".
func overwriteSpec() confirmSpec {
	return confirmSpec{tier: confirm.TypeYes, title: "Overwrite", action: "Overwrite",
		lines: []string{"Destination exists. Overwrite replaces its current content."}}
}

type transferCheckedMsg struct {
	id        uint64
	condition *string
	err       error
}

func (m bucketsModel) prepareLocalUpload(source string) (bucketsModel, tea.Cmd) {
	input := textinput.New()
	input.SetValue(m.browsePrefix + filepath.Base(source))
	m.transferReview = &transferReview{id: transferIDs.Add(1), upload: true, source: source, key: input.Value(), name: filepath.Base(source), path: input, overwrite: newConfirmField()}
	return m, m.checkUploadDestination()
}

func (m bucketsModel) checkUploadDestination() tea.Cmd {
	review := *m.transferReview
	bucket := m.items[m.cursor]
	return func() tea.Msg {
		condition, err := m.client.ObjectWriteCondition(context.Background(), bucket.name, review.key, bucket.region)
		return transferCheckedMsg{id: review.id, condition: condition, err: err}
	}
}

func (m bucketsModel) prepareDownload(item awsClient.BrowseItem) (bucketsModel, tea.Cmd) {
	// The suggested local name shows any control or direction characters
	// in the key as visible escapes, so the file cannot hide its real name.
	destination, err := filepath.Abs(clean(filepath.Base(item.Key)))
	if err != nil {
		m.setError("transfer", err)
		return m, nil
	}
	input := textinput.New()
	input.SetValue(destination)
	input.Focus()
	m.transferReview = &transferReview{id: transferIDs.Add(1), key: item.Key, name: item.Name, path: input, editing: true, overwrite: newConfirmField()}
	return m, textinput.Blink
}

func (m bucketsModel) updateTransferChecked(msg transferCheckedMsg) (bucketsModel, tea.Cmd) {
	if m.transferReview == nil || msg.id != m.transferReview.id {
		return m, nil
	}
	r := m.transferReview
	r.condition = msg.condition
	r.exists = msg.condition != nil
	r.unverifiable = errors.Is(msg.err, awsClient.ErrDestinationUnverifiable)
	r.denial = ""
	r.err = msg.err
	if r.unverifiable {
		r.condition, r.exists, r.err = nil, false, nil
		r.denial = awsClient.Message(msg.err)
	}
	r.checked = r.err == nil
	if r.checked && r.exists {
		r.overwrite.start()
	}
	return m, nil
}

func (m bucketsModel) updateTransferReview(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	r := m.transferReview
	if msg.String() == "esc" {
		m.transferReview = nil
		return m, nil
	}
	if r.editing {
		if msg.String() == "enter" {
			if r.path.Value() == "" {
				r.err = fmt.Errorf("enter a destination")
				return m, nil
			}
			r.editing = false
			r.path.Blur()
			r.err = nil
			if r.upload {
				r.key = r.path.Value()
				r.checked = false
				r.id = transferIDs.Add(1)
				return m, m.checkUploadDestination()
			}
			info, err := os.Lstat(r.path.Value())
			r.exists = err == nil
			if err != nil && !os.IsNotExist(err) {
				r.err = err
				return m, nil
			}
			if info != nil && !info.Mode().IsRegular() {
				r.err = fmt.Errorf("destination must be a regular file")
				return m, nil
			}
			r.checked = true
			if r.exists {
				r.overwrite.start()
			}
			return m, nil
		}
		var cmd tea.Cmd
		r.path, cmd = r.path.Update(msg)
		return m, cmd
	}
	if r.checked && r.err == nil && r.exists {
		// Overwriting needs "yes"; Tab renames instead.
		if msg.String() == "tab" {
			r.editing = true
			r.overwrite.input.Blur()
			r.path.Focus()
			return m, textinput.Blink
		}
		result, cmd := overwriteSpec().handle(&r.overwrite, msg)
		if result == confirmAccepted {
			return m.startReviewedTransfer()
		}
		return m, cmd
	}
	switch msg.String() {
	case "r":
		r.editing = true
		r.path.Focus()
		return m, textinput.Blink
	case "enter":
		if !r.checked || r.err != nil || r.exists {
			return m, nil
		}
		return m.startReviewedTransfer()
	}
	return m, nil
}

func (m bucketsModel) startReviewedTransfer() (bucketsModel, tea.Cmd) {
	r := *m.transferReview
	bucket := m.items[m.cursor]
	snap := &atomic.Pointer[progress.Snapshot]{}
	snap.Store(&progress.Snapshot{Total: -1})
	ctx, cancel := context.WithCancel(context.Background())
	m.transferReview = nil
	m.failedTransferReview = &r
	m.transferSnap = snap
	m.transferCancel = cancel
	m.transferLastTime = time.Now()
	m.transferLastDone = 0
	m.transferRate = 0
	m.clearError("transfer", "other")
	m.cancelling = false
	m.transferLabel = "Downloading " + r.name
	if r.upload {
		m.transferLabel = "Uploading " + r.name
	}
	return m, tea.Batch(transferTick(), func() tea.Msg {
		defer cancel()
		if r.upload {
			f, err := os.Open(r.source)
			if err != nil {
				return bucketErrorMsg{err: err, kind: "transfer", bucket: bucket.name}
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				return bucketErrorMsg{err: err, kind: "transfer", bucket: bucket.name}
			}
			snap.Store(&progress.Snapshot{Total: info.Size()})
			reader := progress.NewReader(f, func(done int64) { snap.Store(&progress.Snapshot{Done: done, Total: info.Size()}) })
			if err := m.client.UploadStreamConditional(ctx, bucket.name, r.key, bucket.region, reader, awsClient.AutoPartSize(info.Size()), 0, r.condition); err != nil {
				return bucketErrorMsg{err: err, kind: "transfer", bucket: bucket.name}
			}
			return uploadDoneMsg{filename: r.key}
		}
		size, err := m.client.GetObjectSize(ctx, bucket.name, r.key, bucket.region)
		if err != nil {
			size = -1
		}
		snap.Store(&progress.Snapshot{Total: size})
		_, err = awsClient.WriteDownloadSafely(ctx, r.path.Value(), r.exists, func(w io.WriterAt) (int64, error) {
			writer := progress.NewWriterAt(w, func(done int64) { snap.Store(&progress.Snapshot{Done: done, Total: size}) })
			return m.client.DownloadFile(ctx, bucket.name, r.key, bucket.region, writer, 0, 0)
		})
		if err != nil {
			return bucketErrorMsg{err: err, kind: "transfer", bucket: bucket.name}
		}
		return downloadDoneMsg{filename: r.name, path: r.path.Value()}
	})
}

func (m bucketsModel) viewTransferReview() string {
	r := m.transferReview
	title := "Download file"
	destination := r.path.View()
	footer := "Enter: Review destination  Esc: Cancel"
	if r.upload {
		title = "Upload file"
	}
	body := "Destination: " + destination + "\n"
	if r.upload {
		body += "Source: " + clean(r.source) + "\nBucket: " + clean(m.currentBucketName()) + "\n"
	} else {
		body += "Source: " + clean("s3://"+m.currentBucketName()+"/"+r.key) + "\n"
	}
	if r.err != nil && isDenial(r.err) {
		body += noticeBox(noticeTitle, append(denialLines(r.err, ""), "Use r to edit and retry.   "+m.detailsKey()+": Details"), innerWidth(m.width))
	} else if r.err != nil {
		body += errorStyle.Render("Error: "+uploadFailureText(r.err, r.unverifiable)) + "\nUse r to edit and retry.  " + m.detailsKey() + ": Details"
	} else if !r.editing && !r.checked {
		body += "Checking destination..."
	}
	if !r.editing && r.checked {
		footer = "Enter: Transfer  r: Rename  Esc: Cancel"
		if r.exists {
			body += overwriteSpec().body(r.overwrite)
			footer = "Enter: Overwrite  Tab: Rename  Esc: Cancel"
		} else if r.unverifiable && r.err == nil {
			body += unverifiableNotice(r.denial)
			footer = "Enter: Upload anyway  r: Rename  Esc: Cancel"
		}
	}
	return renderPanel(title, body, footer, m.width, m.height)
}

// unverifiableNotice explains an upload whose destination could not be checked.
func unverifiableNotice(denial string) string {
	return "Can't check whether the destination exists.\n" + clean(denial) + "\nUpload will fail rather than overwrite an existing object."
}

// uploadFailureText describes an upload failure. When the destination was
// unverifiable, a failed precondition means If-None-Match found an object.
func uploadFailureText(err error, unverifiable bool) string {
	if unverifiable && awsClient.Explain(err).Kind == awsClient.KindPrecondition {
		return "An object already exists at this key. Nothing was overwritten."
	}
	return errorLine(err)
}
