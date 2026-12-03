package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/model"
)

// A folder whose s3m grant was edited outside s3m is still public. The
// Access view must say so and keep offering to make it private.
func TestAccessShowsCustomisedFolderGrantsAsPublic(t *testing.T) {
	m := newBucketsModel(nil)
	openTestBucket(&m, bucketItem{name: "example-bucket", policyKnown: true})
	m.open.prefixes = []prefixItem{
		prefixItemFor(model.PrefixAccess{Prefix: "docs/", Known: true, IsPublic: true, Customised: true}),
		prefixItemFor(model.PrefixAccess{Prefix: "media/", Known: true, IsPublic: true}),
	}
	lines, _ := m.accessLines(100)
	view := ansi.Strip(strings.Join(lines, "\n"))
	var docs, media string
	for _, l := range strings.Split(view, "\n") {
		switch {
		case strings.Contains(l, "docs/"):
			docs = l
		case strings.Contains(l, "media/"):
			media = l
		}
	}
	if !strings.Contains(docs, "Public (customised)") || !strings.Contains(media, "Public · managed public grant") {
		t.Fatalf("view:\n%s", view)
	}
	if !m.open.prefixes[0].isPublic {
		t.Fatal("a customised grant must stay public so the toggle offers removal")
	}
}

// The bucket row (the root grant) gets the same customised wording.
func TestAccessShowsCustomisedRootGrant(t *testing.T) {
	m := newBucketsModel(nil)
	openTestBucket(&m, bucketItem{name: "example-bucket"})
	m, _ = m.update(prefixesLoadedMsg{bucket: "example-bucket", known: true, rootPublic: true, rootCustomised: true, request: m.open.prefixLoad.next()})
	lines, _ := m.accessLines(100)
	view := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(view, "Public (customised) · s3m grant edited outside s3m") || strings.Contains(view, "managed public read grant") {
		t.Fatalf("view:\n%s", view)
	}
	if !openItem(&m).managedPublic {
		t.Fatal("a customised root grant must stay public so the toggle offers removal")
	}
}
