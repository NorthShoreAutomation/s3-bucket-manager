package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// encodedS3 lists one key holding ESC, URL-encoded as S3 returns it with
// encoding-type=url.
type encodedS3 struct{ awsClient.S3API }

func (encodedS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	if in.EncodingType != s3types.EncodingTypeUrl {
		return nil, &s3types.NoSuchKey{Message: aws.String("deserialization failed")}
	}
	return &s3.ListObjectsV2Output{Contents: []s3types.Object{{Key: aws.String("evil%1B%5B2Jname.txt"), Size: aws.Int64(3)}}}, nil
}

// A key holding ESC lists, keeps its real bytes for API calls, and shows
// as a visible \x1b.
func TestEncodedKeyListsAndShowsAsEscape(t *testing.T) {
	app := NewApp(&awsClient.Client{S3: encodedS3{}})
	next, _ := app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	app = next.(App)
	app.buckets.items = []bucketItem{{name: "bucket-a", region: "us-west-2"}}
	app.buckets.fullBuckets = append([]bucketItem(nil), app.buckets.items...)
	app.buckets.mode = bucketDetail
	app.buckets.loading = true
	app.buckets.bucketUsersLoading = false
	next, _ = app.Update(app.buckets.loadBrowse()())
	app = next.(App)
	if len(app.buckets.browseItems) != 1 || app.buckets.browseItems[0].Key != "evil\x1b[2Jname.txt" {
		t.Fatalf("items: %+v", app.buckets.browseItems)
	}
	view := app.View()
	if strings.ContainsRune(sgrPattern.ReplaceAllString(view, ""), 0x1b) {
		t.Fatal("raw ESC reached the frame")
	}
	if !strings.Contains(ansi.Strip(view), `evil\x1b[2Jname.txt`) {
		t.Fatalf("key not shown as a visible escape:\n%s", ansi.Strip(view))
	}
}
