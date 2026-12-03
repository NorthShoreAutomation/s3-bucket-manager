package aws

import (
	"testing"

	"github.com/dcorbell/s3m/internal/model"
)

func TestLevelForActionIsTheLowestLevel(t *testing.T) {
	cases := map[string]model.PermissionLevel{
		"s3:ListBucket":                 model.PermRead,
		"s3:GetObject":                  model.PermRead,
		"s3:PutObject":                  model.PermReadWrite,
		"s3:AbortMultipartUpload":       model.PermReadWrite,
		"s3:ListBucketMultipartUploads": model.PermReadWrite,
		"s3:DeleteObject":               model.PermReadWriteDelete,
	}
	for action, want := range cases {
		if got, ok := LevelForAction(action); !ok || got != want {
			t.Errorf("%s: got %q %v, want %q", action, got, ok, want)
		}
	}
	for _, action := range []string{"s3:PutBucketPolicy", "iam:ListUsers", ""} {
		if _, ok := LevelForAction(action); ok {
			t.Errorf("%q has no s3m level", action)
		}
	}
}
