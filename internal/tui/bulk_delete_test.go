package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

func TestBulkDeletePreservesCompletedCountAfterStop(t *testing.T) {
	for _, kind := range []string{"folder", "selection"} {
		for _, failure := range []string{"cancel", "service"} {
			t.Run(kind+"/"+failure, func(t *testing.T) {
				app := NewApp(&awsClient.Client{})
				app.width, app.height = 100, 28
				app.buckets.width, app.buckets.height = 100, 25
				app.buckets.items = []bucketItem{{name: "bucket-a", region: "us-west-2"}}
				app.buckets.mode = bucketDetail
				app.buckets.bulkDeleting = true
				app.buckets.bulkDeleteCancel = func() {}
				app.buckets.loading = true
				step := func(msg tea.Msg) tea.Cmd {
					next, cmd := app.Update(msg)
					app = next.(App)
					return cmd
				}
				if kind == "folder" {
					step(folderDeleteProgressMsg{deleted: 1200})
				} else {
					step(selectionDeleteProgressMsg{deleted: 1200})
				}
				if !strings.Contains(app.View(), "1,200 objects removed") {
					t.Fatal("progress count must be visible before failure")
				}
				failureErr := errors.New("service rejected deletion")
				if failure == "cancel" {
					failureErr = fmt.Errorf("could not list objects: %w", context.Canceled)
				}
				// Do not execute the returned refresh command or any cloud operation.
				if step(bucketErrorMsg{err: failureErr, bucket: "bucket-a"}) == nil {
					t.Fatal("failure must queue browser refresh")
				}
				if app.buckets.bulkDeleting || !app.buckets.loading || app.buckets.deleteProgress != "" {
					t.Fatal("expected stopped delete with cleared progress and pending refresh")
				}
				if !strings.Contains(app.View(), "1,200 objects removed") {
					t.Fatal("completed-deletion count must survive in the rendered failure state")
				}
				// A service failure after some deletions opens the partial
				// failure popup, which holds the stop reason; Enter closes it.
				if (app.popup != nil) != (failure == "service") {
					t.Fatalf("popup open = %v for %s", app.popup != nil, failure)
				}
				if app.popup != nil {
					if !strings.Contains(strings.Join(app.popup.lines, " "), "1,200 objects were removed") || !strings.Contains(strings.Join(app.popup.lines, " "), "service rejected deletion") {
						t.Fatalf("popup lacks the count or reason: %q", app.popup.lines)
					}
					step(tea.KeyMsg{Type: tea.KeyEnter})
				}
				step(browseLoadedMsg{bucket: "bucket-a", request: app.buckets.browseRequests.Load()})
				if !strings.Contains(app.View(), "1,200 objects removed") {
					t.Fatal("completed-deletion count must remain visible after refresh")
				}
				// The stop reason was reported once, in the popup, so no error
				// line repeats it after the refresh.
				if app.buckets.loading || app.buckets.errorFor("delete") != nil || app.popup != nil {
					t.Fatal("expected successful browse refresh to clear busy state with the stop reported once")
				}
			})
		}
	}
}
