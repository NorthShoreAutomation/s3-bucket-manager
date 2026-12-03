package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/smithy-go"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/dcorbell/s3m/internal/model"
)

// iamDenied returns an error shaped like a real SDK IAM denial for op.
func iamDenied(op string) error {
	return &smithy.OperationError{
		ServiceID:     "IAM",
		OperationName: op,
		Err:           &accessDeniedAPIError{code: "AccessDenied"},
	}
}

func managedTags() *iam.ListUserTagsOutput {
	return &iam.ListUserTagsOutput{Tags: []iamtypes.Tag{{Key: awssdk.String(managedTagKey), Value: awssdk.String(managedTagValue)}}}
}

func usersNamed(names ...string) *iam.ListUsersOutput {
	out := &iam.ListUsersOutput{}
	for _, n := range names {
		out.Users = append(out.Users, iamtypes.User{UserName: awssdk.String(n)})
	}
	return out
}

func encodedPolicy(t *testing.T, accesses []model.BucketAccess) string {
	t.Helper()
	doc, err := json.Marshal(buildBucketPolicyWithPermissions(accesses, "aws"))
	if err != nil {
		t.Fatal(err)
	}
	return url.QueryEscape(string(doc))
}

// --- ListManagedUsers ---

func TestManagedUsersSummarisesDeniedTags(t *testing.T) {
	names := make([]string, 12)
	for i := range names {
		names[i] = fmt.Sprintf("s3m-u%02d", i)
	}
	m := &safetyIAM{mockIAM: &mockIAM{listUsersOutput: usersNamed(names...)}, tagsErr: iamDenied("ListUserTags")}
	users, err := (&Client{IAM: m}).ListManagedUsers(context.Background())
	if err == nil {
		t.Fatal("expected an error")
	}
	if len(users) != 0 {
		t.Fatalf("no user is known to be managed, got %v", users)
	}
	text := err.Error()
	if !strings.HasPrefix(text, "could not read tags for 12 users: ") {
		t.Fatalf("expected one summarised error, got %q", text)
	}
	if strings.Count(text, "not authorized") > 1 || strings.Contains(text, "\n") {
		t.Fatalf("error must not repeat per user: %q", text)
	}
	if Explain(err).Action != "iam:ListUserTags" {
		t.Fatalf("summary should name the missing action: %q", text)
	}
	if f := Explain(err); f.Kind != KindDenied {
		t.Fatalf("summary must classify as denied, got %v", f.Kind)
	}
	var apiErr *accessDeniedAPIError
	if !errors.As(err, &apiErr) {
		t.Fatal("summary must keep the original denial in its chain")
	}
}

// tagsByUserIAM denies tags for some users only.
type tagsByUserIAM struct {
	*mockIAM
	denied map[string]bool
}

func (m *tagsByUserIAM) ListUserTags(ctx context.Context, p *iam.ListUserTagsInput, opt ...func(*iam.Options)) (*iam.ListUserTagsOutput, error) {
	if m.denied[awssdk.ToString(p.UserName)] {
		return nil, iamDenied("ListUserTags")
	}
	return m.mockIAM.ListUserTags(ctx, p, opt...)
}

func TestManagedUsersReturnsReadableUsersWhenSomeTagsDenied(t *testing.T) {
	m := &tagsByUserIAM{
		mockIAM: &mockIAM{listUsersOutput: usersNamed("s3m-a", "s3m-b", "s3m-c"), listUserTagsOutput: managedTags(),
			listAccessKeysOutput: &iam.ListAccessKeysOutput{}},
		denied: map[string]bool{"s3m-b": true},
	}
	users, err := (&Client{IAM: m}).ListManagedUsers(context.Background())
	if len(users) != 2 || users[0].Name != "s3m-a" || users[1].Name != "s3m-c" {
		t.Fatalf("readable users must be returned, got %v", users)
	}
	if err == nil || !strings.HasPrefix(err.Error(), "could not read tags for 1 user: ") {
		t.Fatalf("expected singular summary, got %v", err)
	}
}

func TestManagedUsersSummarisesDeniedKeyCounts(t *testing.T) {
	m := &safetyIAM{mockIAM: &mockIAM{listUsersOutput: usersNamed("s3m-a", "s3m-b", "s3m-c"), listUserTagsOutput: managedTags()},
		keysErr: iamDenied("ListAccessKeys")}
	users, err := (&Client{IAM: m}).ListManagedUsers(context.Background())
	if len(users) != 3 {
		t.Fatalf("users must be kept, got %v", users)
	}
	for _, u := range users {
		if u.KeyCountKnown {
			t.Fatalf("key count must stay unknown for %s", u.Name)
		}
	}
	if err == nil || !strings.HasPrefix(err.Error(), "could not read access keys for 3 users: ") {
		t.Fatalf("expected one summarised key error, got %v", err)
	}
	if Explain(err).Kind != KindDenied {
		t.Fatal("key summary must classify as denied")
	}
}

// inflightIAM records the maximum number of concurrent per-user IAM calls.
type inflightIAM struct {
	*mockIAM
	cur, peak atomic.Int32
}

func (m *inflightIAM) track() func() {
	n := m.cur.Add(1)
	for {
		p := m.peak.Load()
		if n <= p || m.peak.CompareAndSwap(p, n) {
			break
		}
	}
	time.Sleep(2 * time.Millisecond)
	return func() { m.cur.Add(-1) }
}

func (m *inflightIAM) ListUserTags(ctx context.Context, p *iam.ListUserTagsInput, opt ...func(*iam.Options)) (*iam.ListUserTagsOutput, error) {
	defer m.track()()
	return m.mockIAM.ListUserTags(ctx, p, opt...)
}

func (m *inflightIAM) ListAccessKeys(ctx context.Context, p *iam.ListAccessKeysInput, opt ...func(*iam.Options)) (*iam.ListAccessKeysOutput, error) {
	defer m.track()()
	return m.mockIAM.ListAccessKeys(ctx, p, opt...)
}

func (m *inflightIAM) GetUserPolicy(ctx context.Context, p *iam.GetUserPolicyInput, opt ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error) {
	defer m.track()()
	return m.mockIAM.GetUserPolicy(ctx, p, opt...)
}

func TestManagedUsersBoundsConcurrency(t *testing.T) {
	names := make([]string, 60)
	for i := range names {
		names[i] = fmt.Sprintf("s3m-u%02d", i)
	}
	m := &inflightIAM{mockIAM: &mockIAM{listUsersOutput: usersNamed(names...), listUserTagsOutput: managedTags(),
		listAccessKeysOutput: &iam.ListAccessKeysOutput{},
		getUserPolicyOutput:  &iam.GetUserPolicyOutput{PolicyDocument: awssdk.String(`{"Version":"2012-10-17","Statement":[]}`)}}}
	c := &Client{IAM: m}
	users, err := c.ListManagedUsers(context.Background())
	if err != nil || len(users) != 60 {
		t.Fatalf("got %d users, %v", len(users), err)
	}
	if peak := m.peak.Load(); peak > poolWorkers || peak < 2 {
		t.Fatalf("peak in-flight calls %d, want 2..%d", peak, poolWorkers)
	}
	m.peak.Store(0)
	if _, err := c.ListBucketUsers(context.Background(), "files"); err != nil {
		t.Fatal(err)
	}
	if peak := m.peak.Load(); peak > poolWorkers {
		t.Fatalf("ListBucketUsers peak in-flight calls %d, want <= %d", peak, poolWorkers)
	}
}

// --- ListBucketUsers ---

func TestBucketUsersKeepsCauseOfPolicyReadFailure(t *testing.T) {
	m := &mockIAM{
		listUsersOutput:      usersNamed("s3m-a", "s3m-b"),
		listUserTagsOutput:   managedTags(),
		listAccessKeysOutput: &iam.ListAccessKeysOutput{},
		getUserPolicyErr:     iamDenied("GetUserPolicy"),
	}
	_, err := (&Client{IAM: m}).ListBucketUsers(context.Background(), "files")
	if err == nil || !strings.HasPrefix(err.Error(), "failed to fetch access for 2 users: ") {
		t.Fatalf("expected a summary with the count, got %v", err)
	}
	if Explain(err).Action != "iam:GetUserPolicy" {
		t.Fatalf("summary must keep the cause: %q", err)
	}
	if Explain(err).Kind != KindDenied {
		t.Fatal("summary must classify as denied")
	}
}

// --- DeleteManagedUser ---

type deleteIAM struct {
	*mockIAM
	calls      []string
	policiesFn func() (*iam.ListUserPoliciesOutput, error)
	keysErr    error
}

func (m *deleteIAM) ListUserPolicies(_ context.Context, _ *iam.ListUserPoliciesInput, _ ...func(*iam.Options)) (*iam.ListUserPoliciesOutput, error) {
	m.calls = append(m.calls, "ListUserPolicies")
	if m.policiesFn != nil {
		return m.policiesFn()
	}
	return m.listUserPoliciesOutput, nil
}

func (m *deleteIAM) DeleteUserPolicy(ctx context.Context, p *iam.DeleteUserPolicyInput, opt ...func(*iam.Options)) (*iam.DeleteUserPolicyOutput, error) {
	m.calls = append(m.calls, "DeleteUserPolicy:"+awssdk.ToString(p.PolicyName))
	return m.mockIAM.DeleteUserPolicy(ctx, p, opt...)
}

func (m *deleteIAM) ListAccessKeys(ctx context.Context, p *iam.ListAccessKeysInput, opt ...func(*iam.Options)) (*iam.ListAccessKeysOutput, error) {
	m.calls = append(m.calls, "ListAccessKeys")
	if m.keysErr != nil {
		return nil, m.keysErr
	}
	return m.mockIAM.ListAccessKeys(ctx, p, opt...)
}

func (m *deleteIAM) DeleteAccessKey(ctx context.Context, p *iam.DeleteAccessKeyInput, opt ...func(*iam.Options)) (*iam.DeleteAccessKeyOutput, error) {
	m.calls = append(m.calls, "DeleteAccessKey:"+awssdk.ToString(p.AccessKeyId))
	return m.mockIAM.DeleteAccessKey(ctx, p, opt...)
}

func (m *deleteIAM) DeleteUser(ctx context.Context, p *iam.DeleteUserInput, opt ...func(*iam.Options)) (*iam.DeleteUserOutput, error) {
	m.calls = append(m.calls, "DeleteUser")
	return m.mockIAM.DeleteUser(ctx, p, opt...)
}

func newDeleteIAM() *deleteIAM {
	return &deleteIAM{mockIAM: &mockIAM{
		listUserTagsOutput:     managedTags(),
		listUserPoliciesOutput: &iam.ListUserPoliciesOutput{PolicyNames: []string{policyName, "extra"}},
		listAccessKeysOutput: &iam.ListAccessKeysOutput{AccessKeyMetadata: []iamtypes.AccessKeyMetadata{
			{AccessKeyId: awssdk.String("AKIA1")}, {AccessKeyId: awssdk.String("AKIA2")}}},
	}}
}

func TestDeleteManagedUserHappyPath(t *testing.T) {
	m := newDeleteIAM()
	if err := (&Client{IAM: m}).DeleteManagedUser(context.Background(), "s3m-a"); err != nil {
		t.Fatal(err)
	}
	want := []string{"ListUserPolicies", "DeleteUserPolicy:" + policyName, "DeleteUserPolicy:extra",
		"ListAccessKeys", "DeleteAccessKey:AKIA1", "DeleteAccessKey:AKIA2", "DeleteUser"}
	if !reflect.DeepEqual(m.calls, want) {
		t.Fatalf("calls = %v, want %v", m.calls, want)
	}
}

func assertStoppedAt(t *testing.T, m *deleteIAM, err error, step string, completed []string) {
	t.Helper()
	var partial *PartialUserDeletionError
	if !errors.As(err, &partial) {
		t.Fatalf("expected *PartialUserDeletionError, got %T: %v", err, err)
	}
	if partial.Username != "s3m-a" || partial.Step != step {
		t.Fatalf("stopped at %q for %q, want %q", partial.Step, partial.Username, step)
	}
	if !reflect.DeepEqual(partial.Completed, completed) {
		t.Fatalf("completed = %#v, want %#v", partial.Completed, completed)
	}
	for _, c := range m.calls {
		if c == "DeleteUser" {
			t.Fatal("DeleteUser must not be called after a failed step")
		}
	}
	if Explain(err).Kind != KindDenied {
		t.Fatal("partial deletion must keep the denial classification")
	}
	if !strings.Contains(err.Error(), "stopped at "+step) {
		t.Fatalf("message must name the step: %q", err)
	}
}

func TestDeleteManagedUserStopsAtDeniedPolicyDelete(t *testing.T) {
	m := newDeleteIAM()
	m.deleteUserPolicyErr = iamDenied("DeleteUserPolicy")
	err := (&Client{IAM: m}).DeleteManagedUser(context.Background(), "s3m-a")
	assertStoppedAt(t, m, err, `removing policy "`+policyName+`"`, nil)
	if !strings.Contains(err.Error(), "Completed: nothing") {
		t.Fatalf("message must say nothing was completed: %q", err)
	}
	if len(m.calls) != 2 {
		t.Fatalf("must stop after the first failure, calls = %v", m.calls)
	}
}

func TestDeleteManagedUserStopsAtDeniedKeyDelete(t *testing.T) {
	m := newDeleteIAM()
	m.deleteAccessKeyErr = iamDenied("DeleteAccessKey")
	err := (&Client{IAM: m}).DeleteManagedUser(context.Background(), "s3m-a")
	assertStoppedAt(t, m, err, `deleting access key "AKIA1"`,
		[]string{`removed policy "` + policyName + `"`, `removed policy "extra"`})
	if !strings.Contains(err.Error(), `Completed: removed policy "`+policyName+`", removed policy "extra"`) {
		t.Fatalf("message must list completed steps: %q", err)
	}
}

func TestDeleteManagedUserStopsAtDeniedListings(t *testing.T) {
	m := newDeleteIAM()
	m.policiesFn = func() (*iam.ListUserPoliciesOutput, error) { return nil, iamDenied("ListUserPolicies") }
	err := (&Client{IAM: m}).DeleteManagedUser(context.Background(), "s3m-a")
	assertStoppedAt(t, m, err, "listing policies", nil)

	m = newDeleteIAM()
	m.keysErr = iamDenied("ListAccessKeys")
	err = (&Client{IAM: m}).DeleteManagedUser(context.Background(), "s3m-a")
	assertStoppedAt(t, m, err, "listing access keys",
		[]string{`removed policy "` + policyName + `"`, `removed policy "extra"`})
}

func TestDeleteManagedUserReportsFinalDeleteFailure(t *testing.T) {
	m := newDeleteIAM()
	m.deleteUserErr = iamDenied("DeleteUser")
	err := (&Client{IAM: m}).DeleteManagedUser(context.Background(), "s3m-a")
	var partial *PartialUserDeletionError
	if !errors.As(err, &partial) || partial.Step != "deleting the user" || len(partial.Completed) != 4 {
		t.Fatalf("expected partial deletion at the final step, got %v", err)
	}
}

// --- RotateAccessKey ---

func TestRotateAccessKeyListDenialNamesAction(t *testing.T) {
	m := &safetyIAM{mockIAM: &mockIAM{listUserTagsOutput: managedTags()}, keysErr: iamDenied("ListAccessKeys")}
	_, err := (&Client{IAM: m}).RotateAccessKey(context.Background(), "s3m-a")
	if err == nil || m.created != 0 {
		t.Fatal("a list denial must still block key creation")
	}
	if action := Explain(err).Action; action != "iam:ListAccessKeys" {
		t.Fatalf("the denial must name iam:ListAccessKeys, got %q", action)
	}
}

// --- self-read statement ---

func TestPolicyIncludesSelfReadStatement(t *testing.T) {
	doc, err := json.Marshal(buildBucketPolicyWithPermissions([]model.BucketAccess{{Bucket: "files", Permission: model.PermRead}}, "aws"))
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Version   string
		Statement []json.RawMessage
	}
	if err := json.Unmarshal(doc, &raw); err != nil {
		t.Fatal(err)
	}
	if raw.Version != "2012-10-17" {
		t.Fatalf("Version = %q; ${aws:username} needs 2012-10-17", raw.Version)
	}
	found := false
	for _, s := range raw.Statement {
		var st struct {
			Sid      string
			Effect   string
			Action   []string
			Resource interface{}
		}
		if err := json.Unmarshal(s, &st); err != nil {
			t.Fatal(err)
		}
		if st.Sid != "s3mSelfRead" {
			continue
		}
		found = true
		if st.Effect != "Allow" || st.Resource != "arn:aws:iam::*:user/${aws:username}" {
			t.Fatalf("unexpected self-read statement: %+v", st)
		}
		want := []string{"iam:GetUserPolicy"}
		if !reflect.DeepEqual(st.Action, want) {
			t.Fatalf("self-read actions = %v, want %v", st.Action, want)
		}
	}
	if !found {
		t.Fatalf("policy lacks s3mSelfRead: %s", doc)
	}
}

func TestPolicyRoundTripIgnoresSelfRead(t *testing.T) {
	accesses := []model.BucketAccess{
		{Bucket: "read", Permission: model.PermRead},
		{Bucket: "rw-bucket", Permission: model.PermReadWrite},
		{Bucket: "rwd", Permission: model.PermReadWriteDelete},
	}
	m := &mockIAM{getUserPolicyOutput: &iam.GetUserPolicyOutput{PolicyDocument: awssdk.String(encodedPolicy(t, accesses))}}
	got, err := (&Client{IAM: m}).GetUserBucketAccess(context.Background(), "s3m-a")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, accesses) {
		t.Fatalf("round trip = %v, want %v", got, accesses)
	}
}

// --- OwnAccess ---

type mockSTS struct {
	arn   string
	err   error
	calls int
}

func (m *mockSTS) GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error) {
	m.calls++
	if m.err != nil {
		return nil, m.err
	}
	return &sts.GetCallerIdentityOutput{Arn: awssdk.String(m.arn)}, nil
}

type ownIAM struct {
	*mockIAM
	asked string
}

func (m *ownIAM) GetUserPolicy(ctx context.Context, p *iam.GetUserPolicyInput, opt ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error) {
	m.asked = awssdk.ToString(p.UserName) + "/" + awssdk.ToString(p.PolicyName)
	return m.mockIAM.GetUserPolicy(ctx, p, opt...)
}

func TestOwnAccessReadsOwnPolicy(t *testing.T) {
	accesses := []model.BucketAccess{{Bucket: "files", Permission: model.PermReadWrite}}
	m := &ownIAM{mockIAM: &mockIAM{getUserPolicyOutput: &iam.GetUserPolicyOutput{PolicyDocument: awssdk.String(encodedPolicy(t, accesses))}}}
	s := &mockSTS{arn: "arn:aws:iam::123456789012:user/s3m-alice"}
	own, err := (&Client{IAM: m, STS: s}).OwnAccess(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.asked != "s3m-alice/"+policyName {
		t.Fatalf("read %q, want own s3m policy", m.asked)
	}
	if own.Username != "s3m-alice" || !own.Managed || !reflect.DeepEqual(own.Buckets, accesses) {
		t.Fatalf("unexpected own access: %+v", own)
	}
}

func TestOwnAccessUsesCachedCallerARN(t *testing.T) {
	m := &ownIAM{mockIAM: &mockIAM{getUserPolicyOutput: &iam.GetUserPolicyOutput{PolicyDocument: awssdk.String(encodedPolicy(t, nil))}}}
	s := &mockSTS{arn: "arn:aws:iam::123456789012:user/other"}
	c := &Client{IAM: m, STS: s, CallerARN: "arn:aws:iam::123456789012:user/path/s3m-bob"}
	own, err := c.OwnAccess(context.Background())
	if err != nil || own.Username != "s3m-bob" || s.calls != 0 {
		t.Fatalf("expected cached ARN use, got %+v, %v, sts calls %d", own, err, s.calls)
	}
}

func TestOwnAccessUnavailableForNonUsers(t *testing.T) {
	for _, arn := range []string{
		"arn:aws:sts::123456789012:assumed-role/Admin/session",
		"arn:aws:iam::123456789012:root",
		"arn:aws:sts::123456789012:federated-user/bob",
		"not-an-arn",
	} {
		m := &ownIAM{mockIAM: &mockIAM{}}
		_, err := (&Client{IAM: m, STS: &mockSTS{arn: arn}}).OwnAccess(context.Background())
		if !errors.Is(err, ErrOwnAccessUnavailable) {
			t.Fatalf("%s: expected ErrOwnAccessUnavailable, got %v", arn, err)
		}
		var typed *OwnAccessUnavailableError
		if !errors.As(err, &typed) || typed.Reason == "" {
			t.Fatalf("%s: expected a reason, got %v", arn, err)
		}
		if m.asked != "" {
			t.Fatalf("%s: must not read any policy", arn)
		}
	}
}

func TestOwnAccessDeniedIsClassified(t *testing.T) {
	m := &ownIAM{mockIAM: &mockIAM{getUserPolicyErr: iamDenied("GetUserPolicy")}}
	_, err := (&Client{IAM: m, STS: &mockSTS{arn: "arn:aws:iam::123456789012:user/old"}}).OwnAccess(context.Background())
	if !errors.Is(err, ErrOwnAccessUnavailable) {
		t.Fatalf("expected ErrOwnAccessUnavailable, got %v", err)
	}
	if Explain(err).Kind != KindDenied {
		t.Fatalf("denial must classify as denied: %v", err)
	}
}

func TestOwnAccessCallerIdentityFailure(t *testing.T) {
	_, err := (&Client{IAM: &mockIAM{}, STS: &mockSTS{err: errors.New("boom")}}).OwnAccess(context.Background())
	if !errors.Is(err, ErrOwnAccessUnavailable) {
		t.Fatalf("expected ErrOwnAccessUnavailable, got %v", err)
	}
}

func TestOwnAccessNoPolicyIsUnmanaged(t *testing.T) {
	m := &ownIAM{mockIAM: &mockIAM{getUserPolicyErr: &smithy.GenericAPIError{Code: "NoSuchEntity", Message: "none"}}}
	own, err := (&Client{IAM: m, STS: &mockSTS{arn: "arn:aws:iam::123456789012:user/plain"}}).OwnAccess(context.Background())
	if err != nil || own.Managed || own.Username != "plain" || len(own.Buckets) != 0 {
		t.Fatalf("expected unmanaged, got %+v, %v", own, err)
	}
}

// --- RefreshManagedPolicies ---

type refreshIAM struct {
	*mockIAM
	mu       sync.Mutex
	policies map[string]string // username -> stored (url-encoded) policy
	putErrOn string
	puts     []string
}

func (m *refreshIAM) GetUserPolicy(_ context.Context, p *iam.GetUserPolicyInput, _ ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.policies[awssdk.ToString(p.UserName)]
	if !ok {
		return nil, &smithy.GenericAPIError{Code: "NoSuchEntity", Message: "none"}
	}
	return &iam.GetUserPolicyOutput{PolicyDocument: awssdk.String(doc)}, nil
}

func (m *refreshIAM) PutUserPolicy(_ context.Context, p *iam.PutUserPolicyInput, _ ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	user := awssdk.ToString(p.UserName)
	if user == m.putErrOn {
		return nil, iamDenied("PutUserPolicy")
	}
	m.puts = append(m.puts, user)
	m.policies[user] = url.QueryEscape(awssdk.ToString(p.PolicyDocument))
	return &iam.PutUserPolicyOutput{}, nil
}

func newRefreshIAM() *refreshIAM {
	return &refreshIAM{
		mockIAM: &mockIAM{listUsersOutput: usersNamed("s3m-a", "s3m-b", "s3m-c", "s3m-none"), listUserTagsOutput: managedTags(),
			listAccessKeysOutput: &iam.ListAccessKeysOutput{}},
		policies: map[string]string{
			"s3m-a": url.QueryEscape(`{"Version":"2012-10-17","Statement":[{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/*"]}]}`),
			"s3m-b": url.QueryEscape(`{"Version":"2012-10-17","Statement":[{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:ListBucket","s3:AbortMultipartUpload","s3:ListMultipartUploadParts","s3:ListBucketMultipartUploads"],"Resource":["arn:aws:s3:::beta","arn:aws:s3:::beta/*"]}]}`),
			"s3m-c": url.QueryEscape(`{"Version":"2012-10-17","Statement":[{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:ListBucket","s3:AbortMultipartUpload","s3:ListMultipartUploadParts","s3:ListBucketMultipartUploads","s3:DeleteObject"],"Resource":["arn:aws:s3:::gamma","arn:aws:s3:::gamma/*"]}]}`),
		},
	}
}

func TestRefreshManagedPoliciesAddsSelfReadKeepingAccess(t *testing.T) {
	m := newRefreshIAM()
	c := &Client{IAM: m}
	before := map[string][]model.BucketAccess{}
	for _, u := range []string{"s3m-a", "s3m-b", "s3m-c"} {
		a, err := c.GetUserBucketAccess(context.Background(), u)
		if err != nil {
			t.Fatal(err)
		}
		before[u] = a
	}
	res, err := c.RefreshManagedPolicies(context.Background())
	if err != nil || res.Updated != 3 || len(res.Customised) != 0 {
		t.Fatalf("refresh %+v, err %v; want 3 updated, nil", res, err)
	}
	if _, ok := m.policies["s3m-none"]; ok {
		t.Fatal("a user without an s3m policy must not gain one")
	}
	for u, want := range before {
		got, err := c.GetUserBucketAccess(context.Background(), u)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s access changed: %v -> %v (%v)", u, want, got, err)
		}
		doc, _ := url.QueryUnescape(m.policies[u])
		if !strings.Contains(doc, `"Sid":"s3mSelfRead"`) {
			t.Fatalf("%s policy lacks self-read: %s", u, doc)
		}
	}
}

func TestRefreshManagedPoliciesContinuesPastFailure(t *testing.T) {
	m := newRefreshIAM()
	m.putErrOn = "s3m-b"
	res, err := (&Client{IAM: m}).RefreshManagedPolicies(context.Background())
	if res.Updated != 2 || err == nil {
		t.Fatalf("updated %d, err %v; want 2 and an error", res.Updated, err)
	}
	if !reflect.DeepEqual(res.Skipped, []string{"s3m-b"}) {
		t.Fatalf("Skipped = %v, want [s3m-b]", res.Skipped)
	}
	if !strings.Contains(err.Error(), `"s3m-b"`) || Explain(err).Kind != KindDenied {
		t.Fatalf("error must name the user and stay classified: %v", err)
	}
	sort.Strings(m.puts)
	if !reflect.DeepEqual(m.puts, []string{"s3m-a", "s3m-c"}) {
		t.Fatalf("users after the failure must still be refreshed, puts = %v", m.puts)
	}
}

func TestRefreshManagedPoliciesContinuesPastUnreadablePolicy(t *testing.T) {
	m := newRefreshIAM()
	m.policies["s3m-a"] = "%zz" // not URL-decodable
	m.putErrOn = "s3m-c"
	res, err := (&Client{IAM: m}).RefreshManagedPolicies(context.Background())
	if res.Updated != 1 || err == nil || !reflect.DeepEqual(res.Skipped, []string{"s3m-a", "s3m-c"}) {
		t.Fatalf("res %+v, err %v; want s3m-b updated and s3m-a, s3m-c skipped", res, err)
	}
	if !strings.Contains(err.Error(), `"s3m-a"`) || !strings.Contains(err.Error(), `"s3m-c"`) {
		t.Fatalf("error must name every skipped user: %v", err)
	}
}

func TestRefreshManagedPoliciesStopsWhenUsersUnreadable(t *testing.T) {
	m := &safetyIAM{mockIAM: &mockIAM{listUsersOutput: usersNamed("s3m-a")}, tagsErr: iamDenied("ListUserTags")}
	res, err := (&Client{IAM: m}).RefreshManagedPolicies(context.Background())
	if res.Updated != 0 || err == nil || m.putUserPolicyInput != nil {
		t.Fatalf("must not write anything when users are unreadable: %d, %v", res.Updated, err)
	}
}

// cancelIAM cancels the refresh while the policy of cancelOn is written.
type cancelIAM struct {
	*refreshIAM
	cancelOn string
	cancel   context.CancelFunc
	reads    []string
}

func (m *cancelIAM) GetUserPolicy(ctx context.Context, p *iam.GetUserPolicyInput, o ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error) {
	m.reads = append(m.reads, awssdk.ToString(p.UserName))
	return m.refreshIAM.GetUserPolicy(ctx, p, o...)
}

func (m *cancelIAM) PutUserPolicy(ctx context.Context, p *iam.PutUserPolicyInput, o ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error) {
	out, err := m.refreshIAM.PutUserPolicy(ctx, p, o...)
	if awssdk.ToString(p.UserName) == m.cancelOn {
		m.cancel()
	}
	return out, err
}

func TestRefreshManagedPoliciesStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := &cancelIAM{refreshIAM: newRefreshIAM(), cancelOn: "s3m-a", cancel: cancel}
	res, err := (&Client{IAM: m}).RefreshManagedPolicies(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want a cancellation", err)
	}
	if res.Updated != 1 || len(res.Skipped) != 0 {
		t.Fatalf("res %+v; want 1 updated and no untried user listed as skipped", res)
	}
	if !reflect.DeepEqual(m.puts, []string{"s3m-a"}) || !reflect.DeepEqual(m.reads, []string{"s3m-a"}) {
		t.Fatalf("users after the cancel were tried: reads %v, puts %v", m.reads, m.puts)
	}
	if !strings.Contains(err.Error(), "1 updated") {
		t.Fatalf("the error must keep the updated count: %v", err)
	}
}

// A request cut short by the cancel is not a per-user failure either.
func TestRefreshManagedPoliciesCancelledMidRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := &cancelIAM{refreshIAM: newRefreshIAM(), cancelOn: "s3m-b", cancel: cancel}
	m.putErrOn = "s3m-b"
	res, err := (&Client{IAM: m}).RefreshManagedPolicies(ctx)
	if !errors.Is(err, context.Canceled) || res.Updated != 1 || len(res.Skipped) != 0 {
		t.Fatalf("res %+v, err %v; want a cancellation with 1 updated, none skipped", res, err)
	}
}
