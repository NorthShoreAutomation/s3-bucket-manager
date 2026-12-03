package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/awstest"
)

func TestEmptyFolderShowsOnlyTheMessageAndFolderActions(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.browseItems, a.buckets.fullBrowse = nil, nil
	a.buckets.browseCursor = 0
	view := ansi.Strip(a.View())
	if !strings.Contains(view, "This folder is empty") || strings.Contains(view, "NAME") {
		t.Fatalf("empty folder view:\n%s", view)
	}
	hints := bottomBorder(a)
	for _, want := range []string{"u upload", "n folder", "/ filter", "? commands"} {
		if !strings.Contains(hints, want) {
			t.Fatalf("missing %q: %q", want, hints)
		}
	}
	for _, banned := range []string{"d download", "s share", "x delete", "Space select", "i path"} {
		if strings.Contains(hints, banned) {
			t.Fatalf("item action %q hinted in an empty folder: %q", banned, hints)
		}
	}
}

func TestInfoPanelDescribesTheFolderWhenNothingIsFocused(t *testing.T) {
	a := layoutApp(140, 30)
	a.buckets.browseItems, a.buckets.fullBrowse = nil, nil
	a.access.Record("demo-media-archive", "clients/acme/", capListFiles, stateAllowed, sourceProbe, "")
	view := ansi.Strip(a.View())
	for _, want := range []string{"acme/", "0 items", "YOUR ACCESS", "List files"} {
		if !strings.Contains(view, want) {
			t.Fatalf("Info panel missing %q:\n%s", want, view)
		}
	}
	// At the bucket root the folder is the bucket.
	a.buckets.browsePrefix = ""
	if view := ansi.Strip(a.View()); !strings.Contains(view, "│ demo-media-archive") && !strings.Contains(view, "0 items") {
		t.Fatalf("root Info panel:\n%s", view)
	}
}

func TestOpenByNameValidatesTheNormalisedName(t *testing.T) {
	for input, want := range map[string]string{"name-ok": "name-ok", "s3://name-ok": "name-ok", "s3://name-ok/path/": "name-ok", " s3://name.ok/a/b.txt ": "name.ok"} {
		got := normalizeBucketName(input)
		if got != want || validateBucketName(got) != nil {
			t.Errorf("%q → %q (%v), want %q", input, got, validateBucketName(got), want)
		}
	}
	for _, input := range []string{"bad\x1bname", "na\nme", "tab\tname"} {
		// The text field strips control characters as they are typed; the
		// validator refuses them too.
		if validateBucketName(normalizeBucketName(input)) == nil {
			t.Errorf("%q accepted", input)
		}
	}
	for _, input := range []string{"Name", "a..b", "1.2.3.4", "arn:aws:s3:us-west-2:111122223333:accesspoint/ap", "", "ab"} {
		a := layoutApp(100, 30)
		a.screen = screenBuckets
		a.buckets.mode = bucketsList
		step(&a, key("o"))
		a.buckets.openInput.SetValue(input)
		step(&a, tea.KeyMsg{Type: tea.KeyEnter})
		if a.buckets.mode != bucketsOpenByName || a.buckets.openResolving {
			t.Errorf("%q accepted", input)
			continue
		}
		if input != "" && a.buckets.errorFor("open") == nil {
			t.Errorf("%q rejected without a reason", input)
		}
	}
}

func TestNoScreenSuggestsCLIFlags(t *testing.T) {
	for _, size := range append(layoutSizes, [2]int{60, 12}) {
		for _, scene := range layoutScenes {
			a := layoutApp(size[0], size[1])
			scene.setup(&a)
			// "your s3m access policy" names the policy, not a command.
			view := strings.ReplaceAll(ansi.Strip(a.View()), "s3m access policy", "")
			for _, banned := range []string{"--bucket", "--profile", "--region", "s3m --", "s3m access", "s3m <"} {
				if strings.Contains(view, banned) {
					t.Fatalf("%s at %dx%d suggests %q:\n%s", scene.name, size[0], size[1], banned, view)
				}
			}
		}
	}
	if got := viewBucketsUnavailable(awstest.Denied("S3", "ListBuckets", "s3:ListAllMyBuckets")); strings.Contains(got, "--") {
		t.Fatalf("users bucket picker suggests a flag: %q", got)
	}
}
