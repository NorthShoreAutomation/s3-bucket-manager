package tui

import (
	"strings"
	"testing"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

func TestCustomisedPolicyShowsGrantsWithNote(t *testing.T) {
	m := newUsersModel(nil)
	m.mode = usersDetail
	m.detailUser = "s3m-a"
	m.detailRequest = 7
	m.width, m.height = 100, 30
	err := &awsClient.CustomisedPolicyError{Username: "s3m-a", Reasons: []string{`statement "Extra" was not written by s3m`}}
	m, _ = m.update(usersResultMsg{id: 7, kind: "access", username: "s3m-a",
		access: []model.BucketAccess{{Bucket: "alpha", Permission: model.PermRead}}, err: err})
	view := m.view()
	if !strings.Contains(view, "alpha") {
		t.Fatalf("s3m grants must stay visible:\n%s", view)
	}
	if !strings.Contains(view, "edit in IAM") {
		t.Fatalf("view must say the policy is customised:\n%s", view)
	}
}
