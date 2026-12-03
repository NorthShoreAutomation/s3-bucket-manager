package aws

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"unicode"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/smithy-go"

	"github.com/dcorbell/s3m/internal/model"
)

// rwdBuckets returns n read-write-delete grants on bucket names of length size.
func rwdBuckets(n, size int) []model.BucketAccess {
	out := make([]model.BucketAccess, 0, n)
	for i := range n {
		name := fmt.Sprintf("example-bucket-%d", i)
		name += strings.Repeat("x", size-len(name))
		out = append(out, model.BucketAccess{Bucket: name, Permission: model.PermReadWriteDelete})
	}
	return out
}

// iamPolicySize counts characters the way IAM does for its inline policy
// quota: whitespace is not counted.
func iamPolicySize(doc string) int {
	n := 0
	for _, r := range doc {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

func TestSetUserBucketAccessOmitsSelfReadWhenPolicyTooLarge(t *testing.T) {
	// Seven read-write-delete buckets with 20-character names encode to
	// 2,012 characters without the self-read statement and over 2,048 with it.
	accesses := rwdBuckets(7, 20)
	mock := &mockIAM{listUserTagsOutput: managedTags(), getUserPolicyErr: &smithy.GenericAPIError{Code: "NoSuchEntity"}}
	res, err := (&Client{IAM: mock}).SetUserBucketAccessReport(context.Background(), "s3m-big", accesses)
	if err != nil {
		t.Fatal(err)
	}
	doc := awssdk.ToString(mock.putUserPolicyInput.PolicyDocument)
	if size := iamPolicySize(doc); size > maxInlinePolicySize {
		t.Fatalf("policy is %d characters, over IAM's %d limit", size, maxInlinePolicySize)
	}
	if strings.Contains(doc, selfReadSid) || !res.SelfReadOmitted {
		t.Fatalf("self-read must be left out and reported: omitted=%v doc=%s", res.SelfReadOmitted, doc)
	}
	got, err := parseBucketAccess(url.QueryEscape(doc), defaultPartition)
	if err != nil || len(got) != 7 {
		t.Fatalf("policy without self-read must still parse as s3m's: %v, %v", got, err)
	}
}

func TestSetUserBucketAccessKeepsSelfReadWhenItFits(t *testing.T) {
	mock := &mockIAM{listUserTagsOutput: managedTags(), getUserPolicyErr: &smithy.GenericAPIError{Code: "NoSuchEntity"}}
	res, err := (&Client{IAM: mock}).SetUserBucketAccessReport(context.Background(), "s3m-small", rwdBuckets(6, 20))
	if err != nil || res.SelfReadOmitted {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if !strings.Contains(awssdk.ToString(mock.putUserPolicyInput.PolicyDocument), selfReadSid) {
		t.Fatal("self-read must be kept when the policy fits")
	}
}

func TestSevenRWDBucketsWith24CharNamesOmitSelfRead(t *testing.T) {
	// The reviewer's case. With 24-character names the bucket statements alone
	// are over the limit, so IAM still decides; s3m sends the smaller document.
	accesses := rwdBuckets(7, 24)
	mock := &mockIAM{listUserTagsOutput: managedTags(), getUserPolicyErr: &smithy.GenericAPIError{Code: "NoSuchEntity"}}
	res, err := (&Client{IAM: mock}).SetUserBucketAccessReport(context.Background(), "s3m-big", accesses)
	if err != nil {
		t.Fatal(err)
	}
	if !res.SelfReadOmitted || strings.Contains(awssdk.ToString(mock.putUserPolicyInput.PolicyDocument), selfReadSid) {
		t.Fatalf("self-read must be left out: %+v", res)
	}
}

func TestCreateManagedUserReportsOmittedSelfRead(t *testing.T) {
	mock := &mockIAM{
		createUserOutput:      &iam.CreateUserOutput{},
		createAccessKeyOutput: &iam.CreateAccessKeyOutput{AccessKey: &iamtypes.AccessKey{AccessKeyId: awssdk.String("AKIAEXAMPLE")}},
	}
	_, res, err := (&Client{IAM: mock}).CreateManagedUserReport(context.Background(), "s3m-big", rwdBuckets(7, 20))
	if err != nil || !res.SelfReadOmitted {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if strings.Contains(awssdk.ToString(mock.putUserPolicyInput.PolicyDocument), selfReadSid) {
		t.Fatal("self-read must be left out")
	}
}

func TestRefreshReportsUsersWithoutSelfRead(t *testing.T) {
	m := newRefreshIAM()
	big, _, err := encodeBucketPolicy(rwdBuckets(7, 20), defaultPartition)
	if err != nil {
		t.Fatal(err)
	}
	m.policies["s3m-b"] = url.QueryEscape(big)
	res, err := (&Client{IAM: m}).RefreshManagedPolicies(context.Background())
	if err != nil || res.Updated != 3 {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if len(res.SelfReadOmitted) != 1 || res.SelfReadOmitted[0] != "s3m-b" {
		t.Fatalf("SelfReadOmitted = %v, want [s3m-b]", res.SelfReadOmitted)
	}
}
