package tui

import (
	"time"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// The results the bucket screens handle.

type bucketsLoadedMsg struct {
	buckets []bucketItem
	request uint64
}

type bucketStatsMsg struct {
	name      string
	objects   int64
	sizeBytes int64
	known     bool
	updated   time.Time
	err       error
}

type deleteProgressMsg struct {
	deleted int64
}

type prefixesLoadedMsg struct {
	bucket     string
	prefixes   []prefixItem
	request    uint64
	rootPublic bool
	// rootCustomised: the root grant is public but was edited outside s3m.
	rootCustomised bool
	known          bool
	policyErr      error // set when known is false because the policy read was denied
}

// operationDoneMsg reports a finished change. caps, bucket and prefix say
// which capabilities it proved; empty bucket and prefix mean the open ones.
type operationDoneMsg struct {
	message        string
	caps           []capability
	bucket, prefix string
	task           uint64
}

type browseLoadedMsg struct {
	items   []awsClient.BrowseItem
	bucket  string
	prefix  string
	request uint64
}

type browseFolderCreatedMsg struct {
	prefix  string
	message string
	task    uint64
}

type folderCountedMsg struct {
	bucket      bucketItem
	prefix      string
	request     uint64
	name        string
	key         string
	count       int64
	isPublic    bool
	publicKnown bool
}

type folderDeleteProgressMsg struct {
	deleted int64
}

type selectionDeleteProgressMsg struct {
	deleted int64
}

type downloadDoneMsg struct {
	filename string
	path     string
	task     uint64
}

type uploadDoneMsg struct {
	filename string
	task     uint64
}

type bucketUsersLoadedMsg struct {
	bucket  string
	users   []model.UserPermission
	err     error
	request uint64
}

type userPickerLoadedMsg struct {
	bucket string
	items  []userItem
}

type bucketAccessUpdatedMsg struct {
	bucket  string
	message string
	note    string // the self-read note, when the new policy left it out
	users   []model.UserPermission
	// removed, if set, is the user whose access was removed: the users
	// with access are then the current ones without them, and users is nil.
	removed string
	task    uint64
}

// directBucketMetadataLoadedMsg carries the bucket's metadata and the
// errors behind any part that could not be read; they feed the access record.
type directBucketMetadataLoadedMsg struct {
	bucket    bucketItem
	request   uint64
	listErr   error // ListBuckets, in --bucket mode
	statsErr  error // CloudWatch statistics
	publicErr error // public access block
}
