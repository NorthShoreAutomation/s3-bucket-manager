package aws

import (
	"context"
	"encoding/json"
	"errors"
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

// limitIAM rejects PutUserPolicy with LimitExceeded for the first reject
// calls, as IAM does when a user's inline policies are over the aggregate
// limit, and records every document it was sent.
type limitIAM struct {
	*mockIAM
	reject int
	docs   []string
}

func (m *limitIAM) PutUserPolicy(_ context.Context, p *iam.PutUserPolicyInput, _ ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error) {
	m.docs = append(m.docs, awssdk.ToString(p.PolicyDocument))
	if len(m.docs) <= m.reject {
		return nil, &smithy.OperationError{ServiceID: "IAM", OperationName: "PutUserPolicy",
			Err: &smithy.GenericAPIError{Code: "LimitExceeded", Message: "Maximum policy size of 2048 bytes exceeded for user demo-uploader"}}
	}
	return &iam.PutUserPolicyOutput{}, nil
}

func newLimitIAM(reject int) *limitIAM {
	return &limitIAM{reject: reject, mockIAM: &mockIAM{
		listUserTagsOutput:    managedTags(),
		getUserPolicyErr:      &smithy.GenericAPIError{Code: "NoSuchEntity"},
		createUserOutput:      &iam.CreateUserOutput{},
		createAccessKeyOutput: &iam.CreateAccessKeyOutput{AccessKey: &iamtypes.AccessKey{AccessKeyId: awssdk.String("AKIAEXAMPLE")}},
	}}
}

// checkRetriedOnce checks the first put carried self-read and the only retry
// did not.
func checkRetriedOnce(t *testing.T, docs []string) {
	t.Helper()
	if len(docs) != 2 {
		t.Fatalf("want exactly one retry, got %d puts", len(docs))
	}
	if !strings.Contains(docs[0], selfReadSid) || strings.Contains(docs[1], selfReadSid) {
		t.Fatalf("retry must drop only the self-read statement:\n%s\n%s", docs[0], docs[1])
	}
}

func TestSetUserBucketAccessRetriesWithoutSelfReadOnLimitExceeded(t *testing.T) {
	m := newLimitIAM(1)
	res, err := (&Client{IAM: m}).SetUserBucketAccessReport(context.Background(), "s3m-demo-uploader", rwdBuckets(1, 20))
	if err != nil || !res.SelfReadOmitted {
		t.Fatalf("res %+v, err %v; want saved without self-read", res, err)
	}
	checkRetriedOnce(t, m.docs)
}

func TestSetUserBucketAccessReturnsTheRetryError(t *testing.T) {
	m := newLimitIAM(2)
	res, err := (&Client{IAM: m}).SetUserBucketAccessReport(context.Background(), "s3m-demo-uploader", rwdBuckets(1, 20))
	if err == nil || Explain(err).Code != "LimitExceeded" || res.SelfReadOmitted {
		t.Fatalf("res %+v, err %v; want the retry's LimitExceeded", res, err)
	}
	checkRetriedOnce(t, m.docs)
}

func TestNoRetryWhenSelfReadWasAlreadyLeftOut(t *testing.T) {
	m := newLimitIAM(2)
	_, err := (&Client{IAM: m}).SetUserBucketAccessReport(context.Background(), "s3m-demo-uploader", rwdBuckets(7, 20))
	if err == nil || len(m.docs) != 1 {
		t.Fatalf("a document without self-read must not be retried: %d puts, %v", len(m.docs), err)
	}
}

func TestNoRetryOnOtherPutFailures(t *testing.T) {
	m := &mockIAM{listUserTagsOutput: managedTags(), getUserPolicyErr: &smithy.GenericAPIError{Code: "NoSuchEntity"}, putUserPolicyErr: iamDenied("PutUserPolicy")}
	res, err := (&Client{IAM: m}).SetUserBucketAccessReport(context.Background(), "s3m-demo-uploader", rwdBuckets(1, 20))
	if err == nil || res.SelfReadOmitted || !strings.Contains(awssdk.ToString(m.putUserPolicyInput.PolicyDocument), selfReadSid) {
		t.Fatalf("a denial must not be retried without self-read: %+v, %v", res, err)
	}
}

func TestCreateManagedUserRetriesWithoutSelfReadOnLimitExceeded(t *testing.T) {
	m := newLimitIAM(1)
	_, res, err := (&Client{IAM: m}).CreateManagedUserReport(context.Background(), "demo-uploader", rwdBuckets(1, 20))
	if err != nil || !res.SelfReadOmitted {
		t.Fatalf("res %+v, err %v", res, err)
	}
	checkRetriedOnce(t, m.docs)

	m = newLimitIAM(2)
	_, _, err = (&Client{IAM: m}).CreateManagedUserReport(context.Background(), "demo-uploader", rwdBuckets(1, 20))
	var partial *PartialUserCreationError
	if !errors.As(err, &partial) || partial.Step != "access policy" || Explain(err).Code != "LimitExceeded" {
		t.Fatalf("err %v; want the retry's LimitExceeded as a partial creation", err)
	}
	checkRetriedOnce(t, m.docs)
}

// refreshLimitIAM is refreshIAM whose put for one user fails with
// LimitExceeded while the document carries self-read.
type refreshLimitIAM struct {
	*refreshIAM
	limited string
	always  bool
	puts    map[string]int
}

func (m *refreshLimitIAM) PutUserPolicy(ctx context.Context, p *iam.PutUserPolicyInput, o ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error) {
	user := awssdk.ToString(p.UserName)
	m.puts[user]++
	if user == m.limited && (m.always || strings.Contains(awssdk.ToString(p.PolicyDocument), selfReadSid)) {
		return nil, &smithy.OperationError{ServiceID: "IAM", OperationName: "PutUserPolicy",
			Err: &smithy.GenericAPIError{Code: "LimitExceeded", Message: "Maximum policy size exceeded"}}
	}
	return m.refreshIAM.PutUserPolicy(ctx, p, o...)
}

func TestRefreshRetriesWithoutSelfReadOnLimitExceeded(t *testing.T) {
	m := &refreshLimitIAM{refreshIAM: newRefreshIAM(), limited: "s3m-b", puts: map[string]int{}}
	res, err := (&Client{IAM: m}).RefreshManagedPolicies(context.Background())
	if err != nil || res.Updated != 3 || len(res.SelfReadOmitted) != 1 || res.SelfReadOmitted[0] != "s3m-b" || m.puts["s3m-b"] != 2 {
		t.Fatalf("res %+v, err %v, puts %v", res, err, m.puts)
	}

	m = &refreshLimitIAM{refreshIAM: newRefreshIAM(), limited: "s3m-b", always: true, puts: map[string]int{}}
	res, err = (&Client{IAM: m}).RefreshManagedPolicies(context.Background())
	if err == nil || res.Updated != 2 || len(res.Skipped) != 1 || res.Skipped[0] != "s3m-b" || len(res.SelfReadOmitted) != 0 || m.puts["s3m-b"] != 2 {
		t.Fatalf("res %+v, err %v, puts %v; want s3m-b skipped after one retry", res, err, m.puts)
	}
	if Explain(err).Code != "LimitExceeded" {
		t.Fatalf("err %v must stay classified", err)
	}
}

// boundaryAccesses is 14 buckets b00..b13. The first has level first and
// a name padded to firstLen characters; the rest are read-only.
func boundaryAccesses(first model.PermissionLevel, firstLen int) []model.BucketAccess {
	out := make([]model.BucketAccess, 0, 14)
	for i := range 14 {
		name, level := fmt.Sprintf("b%02d", i), model.PermRead
		if i == 0 {
			name += strings.Repeat("x", firstLen-len(name))
			level = first
		}
		out = append(out, model.BucketAccess{Bucket: name, Permission: level})
	}
	return out
}

func TestPolicySizeBoundaryIsInclusive(t *testing.T) {
	for _, tc := range []struct {
		name     string
		accesses []model.BucketAccess
		size     int
		omitted  bool
	}{
		{"exactly the limit keeps self-read", boundaryAccesses(model.PermReadWrite, 6), 2048, false},
		{"one over the limit omits it", boundaryAccesses(model.PermRead, 58), 2049, true},
	} {
		full, err := json.Marshal(buildBucketPolicy(tc.accesses, defaultPartition, true))
		if err != nil {
			t.Fatal(err)
		}
		if got := iamPolicySize(string(full)); got != tc.size {
			t.Fatalf("%s: fixture is %d characters with self-read, want exactly %d", tc.name, got, tc.size)
		}
		doc, omitted, err := encodeBucketPolicy(tc.accesses, defaultPartition)
		if err != nil {
			t.Fatal(err)
		}
		if omitted != tc.omitted || strings.Contains(doc, selfReadSid) == tc.omitted {
			t.Fatalf("%s: omitted = %v, want %v", tc.name, omitted, tc.omitted)
		}
	}
}
