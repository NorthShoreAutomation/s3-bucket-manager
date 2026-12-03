package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
)

// bulkDelete is a delete of many objects: a bucket with its contents, a
// folder, or the Files selection. The embedded task is the delete on its
// way; the rest is what its confirmation names and how far it got.
type bulkDelete struct {
	task
	progress string                 // what the delete has done so far, as shown
	removed  int64                  // objects removed so far
	pending  []awsClient.BrowseItem // the selection the confirmation names
	folder   folderDeletePlan       // the folder the confirmation names
	bucket   bucketItem             // the bucket the list's delete confirmation names
}

// folderDeletePlan is a folder delete waiting for its confirmation.
type folderDeletePlan struct {
	bucket bucketItem // the bucket when the count began
	key    string
	count  int64 // current objects under key
	public bool  // the folder has an s3m public grant
	known  bool  // public was read from the bucket policy
}

// begin starts a bulk delete that has removed nothing yet.
func (b *bulkDelete) begin(progress string) (context.Context, uint64) {
	ctx, id := b.start()
	b.progress, b.removed = progress, 0
	return ctx, id
}

// progressed records deleted objects removed so far by the step doing.
func (b *bulkDelete) progressed(doing string, deleted int64) {
	b.removed = deleted
	b.progress = fmt.Sprintf("%s... %s objects removed", doing, formatWithCommas(deleted))
}

// publicGrantCheckWarning is appended to a successful delete when the
// post-delete grant cleanup could not read the bucket policy.
const publicGrantCheckWarning = "could not check public grants (bucket policy not readable)"

// deleteBucketSpec is the confirmation for deleting m.bulkDelete.bucket and
// everything in it.
func (m bucketsModel) deleteBucketSpec() confirmSpec {
	name := m.bulkDelete.bucket.name
	return confirmSpec{tier: confirm.TypeName, title: "Delete bucket", action: "Delete bucket", want: name, lines: []string{
		"Delete this bucket and everything in it?",
		"  " + clean("s3://"+name),
		"Deletes the bucket and all object versions. This cannot be undone."}}
}

// askDeleteFolder asks for the name of the counted folder plan names.
func (m *bucketsModel) askDeleteFolder(plan folderDeletePlan) tea.Cmd {
	m.bulkDelete.folder = plan
	lines := []string{
		"Delete " + formatCount(plan.count) + " current " + pluralNoun(plan.count, "object") + " under:",
		"  " + clean("s3://"+m.currentBucketName()+"/"+plan.key),
		"Previous versions may remain. Deletion cannot be undone here."}
	if !plan.known {
		lines = append(lines, "Public grant status unknown (bucket policy not readable).")
	}
	return m.ask(bucketDetailDeleteFolder, confirmSpec{tier: confirm.TypeName, title: "Delete folder", action: "Delete folder", want: folderName(plan.key), lines: lines}, nil)
}

// askDeleteSelection asks to delete the marked Files rows.
func (m *bucketsModel) askDeleteSelection() tea.Cmd {
	m.bulkDelete.pending = nil
	for _, item := range m.files.items {
		if m.files.selected[item.Key] {
			m.bulkDelete.pending = append(m.bulkDelete.pending, item)
		}
	}
	files, folders := m.selectedBrowseCounts()
	n := len(m.bulkDelete.pending)
	return m.ask(bucketDetailDeleteSelection, confirmSpec{tier: confirm.TypeName, title: "Delete selection", action: "Delete", want: "delete " + plural(n, "item"), lines: []string{
		clean(fmt.Sprintf("Delete %s?", describeBrowseSelection(files, folders))),
		"In:",
		"  " + clean("s3://"+m.currentBucketName()+"/"+m.files.prefix),
		"Deletes current objects recursively. Previous versions may remain. This cannot be undone."}}, nil)
}

// countFolder counts the objects under folder item before its delete is
// confirmed, with the spinner.
func (m bucketsModel) countFolder(item awsClient.BrowseItem) (bucketsModel, tea.Cmd) {
	bucket := m.open.bucket
	m.loading = true
	m.bulkDelete.progress = "Counting objects..."
	request := m.files.load.next()
	prefix := m.files.prefix
	return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
		ctx := context.Background()
		count, err := m.client.CountObjects(ctx, bucket.name, item.Key, bucket.region)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errFolderCount, bucket: bucket.name, prefix: prefix, request: request}
		}
		accesses, err := m.client.GetPrefixAccessStatus(ctx, bucket.name, bucket.region, []string{item.Key})
		if err != nil && !errors.Is(err, awsClient.ErrPolicyUnreadable) {
			return bucketErrorMsg{err: err, kind: errFolderCount, bucket: bucket.name, prefix: prefix, request: request}
		}
		// An unreadable policy leaves the public state unknown; deletion may still proceed.
		known := err == nil && len(accesses) > 0 && accesses[0].Known
		isPublic := known && accesses[0].IsPublic
		return folderCountedMsg{bucket: bucket, prefix: prefix, request: request, name: item.Name, key: item.Key, count: count, isPublic: isPublic, publicKnown: known}
	})
}

func (m bucketsModel) updateConfirmDeleteNonEmpty(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, cmd := m.confirm.handle(msg)
	switch result {
	case confirmAccepted:
		bucket := m.bulkDelete.bucket
		ctx, id := m.bulkDelete.begin("Deleting bucket contents... 0 objects removed")
		m.loading = true
		m.mode = bucketsList
		return m, withTask(id, func() taskResult {
			err := m.client.EmptyBucket(ctx, bucket.name, bucket.region, func(deleted int64) {
				if prog != nil {
					prog.Send(deleteProgressMsg{deleted: deleted})
				}
			})
			if err != nil {
				return bucketErrorMsg{err: err, kind: errDeleteBucket, bucket: bucket.name}
			}
			if err := m.client.DeleteBucket(ctx, bucket.name, bucket.region); err != nil {
				return bucketErrorMsg{err: err, kind: errDeleteBucket, bucket: bucket.name}
			}
			return bucketDeleteCompleteMsg{message: fmt.Sprintf("Deleted bucket %s and its contents", bucket.name)}
		})
	case confirmCancelled:
		m.mode = bucketsList
	}
	return m, cmd
}

func (m bucketsModel) selectedBrowseCounts() (files, folders int) {
	for _, item := range m.files.items {
		if !m.files.selected[item.Key] {
			continue
		}
		if item.IsFolder {
			folders++
		} else {
			files++
		}
	}
	return files, folders
}

func describeBrowseSelection(files, folders int) string {
	parts := make([]string, 0, 2)
	if files > 0 {
		parts = append(parts, plural(files, "file"))
	}
	if folders > 0 {
		parts = append(parts, plural(folders, "folder"))
	}
	return strings.Join(parts, " and ")
}

func (m bucketsModel) updateDeleteSelection(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, typed := m.confirm.handle(msg)
	switch result {
	case confirmAccepted:
		if m.open.bucket.name == "" {
			m.mode = bucketDetail
			m.setDetailMessage("Delete cancelled: bucket is no longer available")
			return m, nil
		}
		bucket := m.open.bucket
		selected := append([]awsClient.BrowseItem{}, m.bulkDelete.pending...)
		if len(selected) == 0 {
			m.mode = bucketDetail
			m.files.selected = nil
			m.setDetailMessage("Delete cancelled: selection is no longer available")
			return m, nil
		}
		ctx, id := m.bulkDelete.begin("Deleting selected items...")
		m.loading = true
		m.mode = bucketDetail
		return m, withTask(id, func() taskResult {
			var deleted int64
			fileKeys := make([]string, 0, len(selected))
			folderKeys := make([]string, 0, len(selected))
			for _, item := range selected {
				if item.IsFolder {
					folderKeys = append(folderKeys, item.Key)
				} else {
					fileKeys = append(fileKeys, item.Key)
				}
			}
			fileDeleted, err := m.client.DeleteObjectKeys(ctx, bucket.name, fileKeys, bucket.region, func(count int64) {
				if prog != nil {
					prog.Send(selectionDeleteProgressMsg{deleted: count})
				}
			})
			if err != nil {
				return bucketErrorMsg{err: err, kind: errDelete}
			}
			deleted = fileDeleted
			deletedFolders := make([]string, 0, len(folderKeys))
			for _, folderKey := range folderKeys {
				before := deleted
				if err := m.client.DeletePrefix(ctx, bucket.name, folderKey, bucket.region, func(folderDeleted int64) {
					deleted = before + folderDeleted
					if prog != nil {
						prog.Send(selectionDeleteProgressMsg{deleted: deleted})
					}
				}); err != nil {
					if len(deletedFolders) > 0 {
						cleanupCtx := context.WithoutCancel(ctx)
						if cleanupErr := m.client.SetPrefixesPrivate(cleanupCtx, bucket.name, deletedFolders, bucket.region); cleanupErr != nil {
							if errors.Is(cleanupErr, awsClient.ErrPolicyUnreadable) {
								return bucketErrorMsg{err: &annotatedError{err: err, suffix: "; " + publicGrantCheckWarning}, kind: errDelete}
							}
							return bucketErrorMsg{err: errors.Join(err, &annotatedError{prefix: "public-access cleanup also failed: ", err: cleanupErr}), kind: errDelete}
						}
					}
					return bucketErrorMsg{err: err, kind: errDelete}
				}
				deletedFolders = append(deletedFolders, folderKey)
			}
			message := fmt.Sprintf(
				"Deleted %s objects across %s selected items",
				formatWithCommas(deleted), formatWithCommas(int64(len(selected))),
			)
			if len(deletedFolders) > 0 {
				if err := m.client.SetPrefixesPrivate(ctx, bucket.name, deletedFolders, bucket.region); err != nil {
					if !errors.Is(err, awsClient.ErrPolicyUnreadable) {
						return bucketErrorMsg{err: err, kind: errDelete}
					}
					message += "; " + publicGrantCheckWarning
				}
			}
			return operationDoneMsg{message: message, bucket: bucket.name, caps: []capability{capDelete}}
		})
	case confirmCancelled:
		m.mode = bucketDetail
	}
	return m, typed
}

func (m bucketsModel) updateDeleteFolder(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, typed := m.confirm.handle(msg)
	switch result {
	case confirmAccepted:
		plan := m.bulkDelete.folder
		bucket := plan.bucket
		if bucket.name == "" || bucket.name != m.currentBucketName() {
			m.mode = bucketDetail
			m.setDetailMessage("Delete cancelled: the original bucket is no longer selected.")
			return m, nil
		}
		m.loading = true
		m.mode = bucketDetail
		folderKey := plan.key
		ctx, id := m.bulkDelete.begin("Deleting folder... 0 objects removed")
		return m, withTask(id, func() taskResult {
			err := m.client.DeletePrefix(ctx, bucket.name, folderKey, bucket.region, func(deleted int64) {
				if prog != nil {
					prog.Send(folderDeleteProgressMsg{deleted: deleted})
				}
			})
			if err != nil {
				return bucketErrorMsg{err: err, kind: errDelete}
			}
			message := fmt.Sprintf("Deleted folder %s and all its contents", folderKey)
			// When the grant state is unknown, still try the cleanup in case the policy became readable.
			if plan.public || !plan.known {
				err = m.client.SetPrefixPrivate(ctx, bucket.name, folderKey, bucket.region)
				if err != nil {
					if !errors.Is(err, awsClient.ErrPolicyUnreadable) {
						return bucketErrorMsg{err: err, kind: errDelete}
					}
					message += "; " + publicGrantCheckWarning
				}
			}
			return operationDoneMsg{message: message, bucket: bucket.name, caps: []capability{capDelete}}
		})
	case confirmCancelled:
		m.bulkDelete.progress = ""
		m.bulkDelete.folder = folderDeletePlan{}
		m.mode = bucketDetail
	}
	return m, typed
}

// askDeleteFile asks for the name of file item before deleting it.
func (m *bucketsModel) askDeleteFile(item awsClient.BrowseItem) tea.Cmd {
	bucket, prefix, client := m.open.bucket, m.files.prefix, m.client
	spec := confirmSpec{tier: confirm.TypeName, title: "Delete file", action: "Delete", want: item.Name,
		lines: []string{"Delete " + clean("s3://"+bucket.name+"/"+item.Key) + "?", "This cannot be undone."}}
	return m.ask(bucketDetailConfirm, spec, func(ctx context.Context) taskResult {
		err := client.DeleteObject(ctx, bucket.name, item.Key, bucket.region)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errDelete}
		}
		return operationDoneMsg{message: fmt.Sprintf("Deleted %s", item.Name), bucket: bucket.name, prefix: prefix, caps: []capability{capDelete}}
	})
}

// updateDeleteMsg handles the progress of a bulk delete.
func (m bucketsModel) updateDeleteMsg(msg tea.Msg) (bucketsModel, tea.Cmd) {
	switch msg := msg.(type) {
	case deleteProgressMsg:
		m.bulkDelete.progressed("Emptying bucket", msg.deleted)
		return m, nil

	case folderDeleteProgressMsg:
		m.bulkDelete.progressed("Deleting folder", msg.deleted)
		return m, nil

	case selectionDeleteProgressMsg:
		m.bulkDelete.progressed("Deleting selected items", msg.deleted)
		return m, nil
	}
	return m, nil
}
