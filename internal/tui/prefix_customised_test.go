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
	m.items = []bucketItem{{name: "example-bucket", policyKnown: true}}
	m.prefixes = []prefixItem{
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
	if !m.prefixes[0].isPublic {
		t.Fatal("a customised grant must stay public so the toggle offers removal")
	}
}
