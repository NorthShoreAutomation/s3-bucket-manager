package aws

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/aws/smithy-go"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"

	"github.com/dcorbell/s3m/internal/model"
)

// scopeIAM is a fake IAM that records every mutating call. managed lists the
// users tagged s3m:managed=true; policies holds raw (unencoded) s3m policy
// documents by user.
type scopeIAM struct {
	*mockIAM
	mu        sync.Mutex
	users     []string
	managed   map[string]bool
	tagsErr   error
	policies  map[string]string
	mutations []string
}

func newScopeIAM(users ...string) *scopeIAM {
	return &scopeIAM{mockIAM: &mockIAM{}, users: users, managed: map[string]bool{}, policies: map[string]string{}}
}

func (m *scopeIAM) mutate(call string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mutations = append(m.mutations, call)
}

func (m *scopeIAM) ListUsers(context.Context, *iam.ListUsersInput, ...func(*iam.Options)) (*iam.ListUsersOutput, error) {
	return usersNamed(m.users...), nil
}
func (m *scopeIAM) ListUserTags(_ context.Context, p *iam.ListUserTagsInput, _ ...func(*iam.Options)) (*iam.ListUserTagsOutput, error) {
	if m.tagsErr != nil {
		return nil, m.tagsErr
	}
	if m.managed[awssdk.ToString(p.UserName)] {
		return managedTags(), nil
	}
	return &iam.ListUserTagsOutput{Tags: []iamtypes.Tag{{Key: awssdk.String("team"), Value: awssdk.String("ops")}}}, nil
}
func (m *scopeIAM) GetUserPolicy(_ context.Context, p *iam.GetUserPolicyInput, _ ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.policies[awssdk.ToString(p.UserName)]
	if !ok {
		return nil, &smithy.GenericAPIError{Code: "NoSuchEntity", Message: "none"}
	}
	return &iam.GetUserPolicyOutput{PolicyDocument: awssdk.String(url.QueryEscape(doc))}, nil
}
func (m *scopeIAM) ListUserPolicies(_ context.Context, p *iam.ListUserPoliciesInput, _ ...func(*iam.Options)) (*iam.ListUserPoliciesOutput, error) {
	return &iam.ListUserPoliciesOutput{PolicyNames: []string{policyName}}, nil
}
func (m *scopeIAM) ListAccessKeys(context.Context, *iam.ListAccessKeysInput, ...func(*iam.Options)) (*iam.ListAccessKeysOutput, error) {
	return &iam.ListAccessKeysOutput{AccessKeyMetadata: []iamtypes.AccessKeyMetadata{{AccessKeyId: awssdk.String("AKIA1")}}}, nil
}
func (m *scopeIAM) PutUserPolicy(_ context.Context, p *iam.PutUserPolicyInput, _ ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error) {
	m.mutate("PutUserPolicy:" + awssdk.ToString(p.UserName))
	m.mu.Lock()
	m.policies[awssdk.ToString(p.UserName)] = awssdk.ToString(p.PolicyDocument)
	m.mu.Unlock()
	return &iam.PutUserPolicyOutput{}, nil
}
func (m *scopeIAM) DeleteUserPolicy(_ context.Context, p *iam.DeleteUserPolicyInput, _ ...func(*iam.Options)) (*iam.DeleteUserPolicyOutput, error) {
	m.mutate("DeleteUserPolicy:" + awssdk.ToString(p.UserName))
	return &iam.DeleteUserPolicyOutput{}, nil
}
func (m *scopeIAM) DeleteUser(_ context.Context, p *iam.DeleteUserInput, _ ...func(*iam.Options)) (*iam.DeleteUserOutput, error) {
	m.mutate("DeleteUser:" + awssdk.ToString(p.UserName))
	return &iam.DeleteUserOutput{}, nil
}
func (m *scopeIAM) DeleteAccessKey(_ context.Context, p *iam.DeleteAccessKeyInput, _ ...func(*iam.Options)) (*iam.DeleteAccessKeyOutput, error) {
	m.mutate("DeleteAccessKey:" + awssdk.ToString(p.UserName))
	return &iam.DeleteAccessKeyOutput{}, nil
}
func (m *scopeIAM) CreateAccessKey(_ context.Context, p *iam.CreateAccessKeyInput, _ ...func(*iam.Options)) (*iam.CreateAccessKeyOutput, error) {
	m.mutate("CreateAccessKey:" + awssdk.ToString(p.UserName))
	return &iam.CreateAccessKeyOutput{AccessKey: &iamtypes.AccessKey{AccessKeyId: awssdk.String("AKIA2"), SecretAccessKey: awssdk.String("s")}}, nil
}
func (m *scopeIAM) UpdateAccessKey(_ context.Context, p *iam.UpdateAccessKeyInput, _ ...func(*iam.Options)) (*iam.UpdateAccessKeyOutput, error) {
	m.mutate("UpdateAccessKey:" + awssdk.ToString(p.UserName))
	return &iam.UpdateAccessKeyOutput{}, nil
}

// s3mDoc wraps statements in a policy document with s3m's current self-read
// statement, as s3m writes it.
func s3mDoc(statements ...string) string {
	self := `{"Action":["iam:GetUserPolicy"],"Effect":"Allow","Resource":"arn:aws:iam::*:user/${aws:username}","Sid":"s3mSelfRead"}`
	return `{"Statement":[` + strings.Join(append(statements, self), ",") + `],"Version":"2012-10-17"}`
}

const s3mReadAlpha = `{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/*"]}`

// customisedPolicies are policies s3m must not rewrite, by what makes them so.
var customisedPolicies = map[string]string{
	"deny":            s3mDoc(`{"Sid":"s3m0","Effect":"Deny","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/*"]}`),
	"condition":       s3mDoc(`{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/*"],"Condition":{"IpAddress":{"aws:SourceIp":"10.0.0.0/8"}}}`),
	"notaction":       s3mDoc(`{"Sid":"s3m0","Effect":"Allow","NotAction":["s3:DeleteObject"],"Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/*"]}`),
	"notresource":     s3mDoc(`{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"NotResource":["arn:aws:s3:::secret/*"]}`),
	"s3 star":         s3mDoc(`{"Sid":"s3m0","Effect":"Allow","Action":"s3:*","Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/*"]}`),
	"foreign sid":     s3mDoc(s3mReadAlpha, `{"Sid":"ReadLogs","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::logs","arn:aws:s3:::logs/*"]}`),
	"s3m prefix sid":  s3mDoc(`{"Sid":"s3mExtra","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::logs","arn:aws:s3:::logs/*"]}`),
	"prefix scoped":   s3mDoc(`{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/reports/*"]}`),
	"wildcard":        s3mDoc(`{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::*","arn:aws:s3:::*/*"]}`),
	"bucket pattern":  s3mDoc(`{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::prod-*","arn:aws:s3:::prod-*/*"]}`),
	"extra action":    s3mDoc(`{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket","s3:PutBucketPolicy"],"Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/*"]}`),
	"other partition": s3mDoc(`{"Sid":"s3m0","Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws-cn:s3:::alpha","arn:aws-cn:s3:::alpha/*"]}`),
	"wide self-read":  s3mDoc(s3mReadAlpha, `{"Sid":"s3mSelfRead","Effect":"Allow","Action":"iam:*","Resource":"*"}`),
	"legacy":          `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:DeleteObject","s3:ListBucket"],"Resource":["arn:aws:s3:::legacy-1","arn:aws:s3:::legacy-1/*","arn:aws:s3:::legacy-2","arn:aws:s3:::legacy-2/*"]}]}`,
	"old version":     `{"Version":"2008-10-17","Statement":[` + s3mReadAlpha + `]}`,
	"policy id":       `{"Version":"2012-10-17","Id":"mine","Statement":[` + s3mReadAlpha + `]}`,
}

func TestCustomisedPoliciesAreDetected(t *testing.T) {
	for name, doc := range customisedPolicies {
		t.Run(name, func(t *testing.T) {
			_, err := parseBucketAccess(url.QueryEscape(doc), "aws")
			var custom *CustomisedPolicyError
			if !errors.As(err, &custom) || !errors.Is(err, ErrCustomisedPolicy) || len(custom.Reasons) == 0 {
				t.Fatalf("expected ErrCustomisedPolicy with reasons, got %v", err)
			}
		})
	}
}

func TestCustomisedPolicyIsReadableButFlagged(t *testing.T) {
	m := newScopeIAM("s3m-a")
	m.managed["s3m-a"] = true
	m.policies["s3m-a"] = customisedPolicies["foreign sid"]
	access, err := (&Client{IAM: m}).GetUserBucketAccess(context.Background(), "s3m-a")
	if !errors.Is(err, ErrCustomisedPolicy) {
		t.Fatalf("expected ErrCustomisedPolicy, got %v", err)
	}
	if want := []model.BucketAccess{{Bucket: "alpha", Permission: model.PermRead}}; !reflect.DeepEqual(access, want) {
		t.Fatalf("read-only view must keep the s3m buckets: %v", access)
	}
	if !strings.Contains(err.Error(), "changed outside s3m") || !strings.Contains(err.Error(), `"ReadLogs"`) {
		t.Fatalf("message must say why the policy is customised: %q", err)
	}
}

func TestWritersRefuseCustomisedPolicies(t *testing.T) {
	for name, doc := range customisedPolicies {
		t.Run(name, func(t *testing.T) {
			m := newScopeIAM("s3m-a")
			m.managed["s3m-a"] = true
			m.policies["s3m-a"] = doc
			c := &Client{IAM: m}
			for _, accesses := range [][]model.BucketAccess{nil, {{Bucket: "alpha", Permission: model.PermReadWrite}}} {
				if err := c.SetUserBucketAccess(context.Background(), "s3m-a", accesses); !errors.Is(err, ErrCustomisedPolicy) {
					t.Fatalf("expected ErrCustomisedPolicy, got %v", err)
				}
			}
			res, err := c.RefreshManagedPolicies(context.Background())
			if err != nil || res.Updated != 0 || !reflect.DeepEqual(res.Customised, []string{"s3m-a"}) {
				t.Fatalf("refresh = %+v, %v; want the user reported as customised", res, err)
			}
			if len(m.mutations) != 0 {
				t.Fatalf("customised policy was modified: %v", m.mutations)
			}
		})
	}
}

func TestRefreshSkipsCustomisedUsersAndContinues(t *testing.T) {
	m := newScopeIAM("s3m-a", "s3m-b", "s3m-c", "plain")
	for _, u := range []string{"s3m-a", "s3m-b", "s3m-c"} {
		m.managed[u] = true
	}
	old := `{"Version":"2012-10-17","Statement":[` + s3mReadAlpha + `,{"Sid":"s3mSelfRead","Effect":"Allow","Action":["iam:GetUser","iam:GetUserPolicy","iam:ListUserPolicies"],"Resource":"arn:aws:iam::*:user/${aws:username}"}]}`
	m.policies["s3m-a"] = old
	m.policies["s3m-b"] = customisedPolicies["deny"]
	m.policies["s3m-c"] = `{"Version":"2012-10-17","Statement":[` + s3mReadAlpha + `]}`
	m.policies["plain"] = `{"Version":"2012-10-17","Statement":[` + s3mReadAlpha + `]}`
	res, err := (&Client{IAM: m}).RefreshManagedPolicies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(m.mutations)
	if res.Updated != 2 || !reflect.DeepEqual(res.Customised, []string{"s3m-b"}) ||
		!reflect.DeepEqual(m.mutations, []string{"PutUserPolicy:s3m-a", "PutUserPolicy:s3m-c"}) {
		t.Fatalf("refresh = %+v, mutations %v", res, m.mutations)
	}
	if m.policies["s3m-a"] != s3mDoc(`{"Action":["s3:GetObject","s3:ListBucket"],"Effect":"Allow","Resource":["arn:aws:s3:::alpha","arn:aws:s3:::alpha/*"],"Sid":"s3m0"}`) {
		t.Fatalf("old self-read must be replaced by the narrow one: %s", m.policies["s3m-a"])
	}
}

func TestPolicyRoundTripIsByteStable(t *testing.T) {
	levels := []model.PermissionLevel{model.PermRead, model.PermReadWrite, model.PermReadWriteDelete}
	sets := [][]model.BucketAccess{nil}
	for _, l := range levels {
		sets = append(sets, []model.BucketAccess{{Bucket: "files", Permission: l}})
	}
	sets = append(sets, []model.BucketAccess{
		{Bucket: "read.example", Permission: model.PermRead},
		{Bucket: "rw-1", Permission: model.PermReadWrite},
		{Bucket: "rwd", Permission: model.PermReadWriteDelete},
	})
	for _, partition := range []string{"aws", "aws-us-gov", "aws-cn"} {
		for _, accesses := range sets {
			first, err := json.Marshal(buildBucketPolicyWithPermissions(accesses, partition))
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := parseBucketAccess(url.QueryEscape(string(first)), partition)
			if err != nil {
				t.Fatalf("%s %v: s3m's own policy must parse: %v", partition, accesses, err)
			}
			if len(accesses) > 0 && !reflect.DeepEqual(parsed, accesses) {
				t.Fatalf("parsed %v, want %v", parsed, accesses)
			}
			second, _ := json.Marshal(buildBucketPolicyWithPermissions(parsed, partition))
			if string(first) != string(second) {
				t.Fatalf("round trip not byte-stable:\n%s\n%s", first, second)
			}
		}
	}
}

// --- managed-user scoping ---

func scopedOps(c *Client) map[string]func() error {
	ctx := context.Background()
	return map[string]func() error{
		"delete user": func() error { return c.DeleteManagedUser(ctx, "victim") },
		"rotate key":  func() error { _, err := c.RotateAccessKey(ctx, "victim"); return err },
		"set access": func() error {
			return c.SetUserBucketAccess(ctx, "victim", []model.BucketAccess{{Bucket: "alpha", Permission: model.PermRead}})
		},
		"remove access": func() error { return c.SetUserBucketAccess(ctx, "victim", nil) },
		"delete key":    func() error { return c.DeleteAccessKey(ctx, "victim", "AKIA1") },
		"deactivate":    func() error { return c.SetAccessKeyActive(ctx, "victim", "AKIA1", false) },
	}
}

func TestUnmanagedUsersAreRefused(t *testing.T) {
	m := newScopeIAM("victim")
	for name, op := range scopedOps(&Client{IAM: m}) {
		err := op()
		var typed *NotManagedUserError
		if !errors.Is(err, ErrNotManagedUser) || !errors.As(err, &typed) || typed.Username != "victim" {
			t.Fatalf("%s: expected ErrNotManagedUser, got %v", name, err)
		}
	}
	if len(m.mutations) != 0 {
		t.Fatalf("unmanaged user was changed: %v", m.mutations)
	}
}

func TestUnreadableTagsRefuse(t *testing.T) {
	m := newScopeIAM("victim")
	m.managed["victim"] = true
	m.tagsErr = iamDenied("ListUserTags")
	for name, op := range scopedOps(&Client{IAM: m}) {
		err := op()
		if !errors.Is(err, ErrNotManagedUser) {
			t.Fatalf("%s: a denied tag read must refuse, got %v", name, err)
		}
		if Explain(err).Kind != KindDenied || Explain(err).Action != "iam:ListUserTags" {
			t.Fatalf("%s: refusal must keep the denial: %v", name, err)
		}
	}
	if len(m.mutations) != 0 {
		t.Fatalf("user was changed without a readable tag: %v", m.mutations)
	}
}

func TestManagedUsersAreStillChanged(t *testing.T) {
	m := newScopeIAM("victim")
	m.managed["victim"] = true
	m.policies["victim"] = s3mDoc(s3mReadAlpha)
	for name, op := range scopedOps(&Client{IAM: m}) {
		if err := op(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if len(m.mutations) == 0 {
		t.Fatal("managed user operations made no calls")
	}
}

// --- self-read and partition ---

func TestSelfReadGrantsOnlyGetUserPolicy(t *testing.T) {
	st := selfReadStatement("aws")
	if !reflect.DeepEqual(st["Action"], []string{"iam:GetUserPolicy"}) {
		t.Fatalf("self-read actions = %v", st["Action"])
	}
	if st["Resource"] != "arn:aws:iam::*:user/${aws:username}" {
		t.Fatalf("self-read resource = %v", st["Resource"])
	}
}

func TestPolicyUsesCallerPartition(t *testing.T) {
	m := newScopeIAM("s3m-a")
	m.managed["s3m-a"] = true
	c := &Client{IAM: m, CallerARN: "arn:aws-us-gov:iam::123456789012:user/admin"}
	if err := c.SetUserBucketAccess(context.Background(), "s3m-a", []model.BucketAccess{{Bucket: "files", Permission: model.PermRead}}); err != nil {
		t.Fatal(err)
	}
	doc := m.policies["s3m-a"]
	for _, want := range []string{`"arn:aws-us-gov:s3:::files"`, `"arn:aws-us-gov:s3:::files/*"`, `"arn:aws-us-gov:iam::*:user/${aws:username}"`} {
		if !strings.Contains(doc, want) {
			t.Fatalf("policy lacks %s: %s", want, doc)
		}
	}
	if strings.Contains(doc, "arn:aws:") {
		t.Fatalf("policy still uses the aws partition: %s", doc)
	}
	if got, err := c.GetUserBucketAccess(context.Background(), "s3m-a"); err != nil || len(got) != 1 {
		t.Fatalf("own partition must parse: %v, %v", got, err)
	}
}

func TestPartitionFromARN(t *testing.T) {
	for arn, want := range map[string]string{
		"arn:aws:iam::1:user/a":              "aws",
		"arn:aws-us-gov:iam::1:user/a":       "aws-us-gov",
		"arn:aws-cn:sts::1:assumed-role/r/s": "aws-cn",
		"":                                   "aws",
		"arn:evil*:iam::1:user/a":            "aws",
	} {
		if got := partitionFromARN(arn); got != want {
			t.Errorf("partitionFromARN(%q) = %q, want %q", arn, got, want)
		}
	}
}

func TestOwnAccessCustomisedMakesNoClaims(t *testing.T) {
	m := newScopeIAM()
	m.policies["s3m-a"] = customisedPolicies["deny"]
	own, err := (&Client{IAM: m, CallerARN: "arn:aws:iam::123456789012:user/s3m-a"}).OwnAccess(context.Background())
	if err != nil || own.Managed || !own.Customised {
		t.Fatalf("customised own policy must not be treated as authoritative: %+v, %v", own, err)
	}
}
