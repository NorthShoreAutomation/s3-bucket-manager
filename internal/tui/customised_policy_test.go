package tui

import (
	"context"
	"strings"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

func TestCustomisedPolicyShowsGrantsWithNote(t *testing.T) {
	m := newUsersModel(nil)
	setUsersMode(&m, usersDetail)
	m.detail.user = "s3m-a"
	m.detail.load = 7
	m.width, m.height = 100, 30
	err := &awsClient.CustomisedPolicyError{Username: "s3m-a", Reasons: []string{`statement "Extra" was not written by s3m`}}
	m, _ = m.update(usersResultMsg{id: 7, kind: "access", username: "s3m-a",
		access: []model.BucketAccess{{Bucket: "alpha", Permission: model.PermRead}}, err: err})
	view := m.view()
	if !strings.Contains(view, "alpha") {
		t.Fatalf("s3m grants must stay visible:\n%s", view)
	}
	if !strings.Contains(view, "Customised policy") || !strings.Contains(view, "Edit it in IAM") {
		t.Fatalf("view must say the policy is customised:\n%s", view)
	}
	for _, hint := range []string{"e edit", "a add", "x remove"} {
		if strings.Contains(view, hint) {
			t.Fatalf("customised policy must not offer %q:\n%s", hint, view)
		}
	}
	for _, k := range []tea.KeyMsg{key("e"), key("a"), key("x"), key("enter")} {
		next, cmd := m.update(k)
		if usersModeOf(next) != usersDetail || cmd != nil {
			t.Fatalf("%q must not start an edit of a customised policy (mode %v)", k.String(), usersModeOf(next))
		}
	}
	assertFixtureBounds(t, view, 100, 30)
}

// noGrantS3 has a bucket policy without any s3m public grant.
type noGrantS3 struct {
	awsClient.S3API
	writes int
}

func (s *noGrantS3) GetBucketPolicy(context.Context, *s3.GetBucketPolicyInput, ...func(*s3.Options)) (*s3.GetBucketPolicyOutput, error) {
	return &s3.GetBucketPolicyOutput{Policy: awssdk.String(`{"Version":"2012-10-17","Statement":[{"Sid":"team","Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket-a/*"}]}`)}, nil
}

func TestPrivateToggleWithoutGrantSaysNothingChanged(t *testing.T) {
	stub := &noGrantS3{}
	m := newBucketsModel(&awsClient.Client{S3: stub})
	setBuckets(&m, []bucketItem{{name: "bucket-a", region: "us-east-1", policyKnown: true}}...)
	openListed(&m)
	m.open.prefixes = []prefixItem{{prefix: "docs/", isPublic: true}} // stale: the grant is already gone
	m.open.accessCursor = 1
	m, _ = m.toggleSelected()
	if m.confirm.run == nil {
		t.Fatal("toggle did not reach its confirmation")
	}
	done, ok := m.confirm.run(context.Background()).(operationDoneMsg)
	if !ok || !strings.Contains(done.message, "nothing changed") || len(done.caps) != 0 {
		t.Fatalf("message must say nothing changed, got %#v", done)
	}
	if stub.writes != 0 {
		t.Fatal("no-op wrote to S3")
	}
}
