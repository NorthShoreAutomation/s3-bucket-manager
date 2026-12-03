package aws

import (
	"context"
	"errors"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// publicS3 keeps one bucket policy and records every public setting change.
type publicS3 struct {
	mockS3
	policy  string
	reads   int
	blocks  []*s3types.PublicAccessBlockConfiguration
	puts    int
	deletes int
}

func (m *publicS3) GetBucketPolicy(context.Context, *s3.GetBucketPolicyInput, ...func(*s3.Options)) (*s3.GetBucketPolicyOutput, error) {
	m.reads++
	if m.policy == "" {
		return nil, &smithy.GenericAPIError{Code: "NoSuchBucketPolicy"}
	}
	return &s3.GetBucketPolicyOutput{Policy: sdkaws.String(m.policy)}, nil
}
func (m *publicS3) GetPublicAccessBlock(context.Context, *s3.GetPublicAccessBlockInput, ...func(*s3.Options)) (*s3.GetPublicAccessBlockOutput, error) {
	t := sdkaws.Bool(true)
	return &s3.GetPublicAccessBlockOutput{PublicAccessBlockConfiguration: &s3types.PublicAccessBlockConfiguration{
		BlockPublicAcls: t, BlockPublicPolicy: t, IgnorePublicAcls: t, RestrictPublicBuckets: t}}, nil
}
func (m *publicS3) PutPublicAccessBlock(_ context.Context, p *s3.PutPublicAccessBlockInput, _ ...func(*s3.Options)) (*s3.PutPublicAccessBlockOutput, error) {
	m.blocks = append(m.blocks, p.PublicAccessBlockConfiguration)
	return &s3.PutPublicAccessBlockOutput{}, nil
}
func (m *publicS3) PutBucketPolicy(_ context.Context, p *s3.PutBucketPolicyInput, _ ...func(*s3.Options)) (*s3.PutBucketPolicyOutput, error) {
	m.puts++
	m.policy = sdkaws.ToString(p.Policy)
	return &s3.PutBucketPolicyOutput{}, nil
}
func (m *publicS3) DeleteBucketPolicy(context.Context, *s3.DeleteBucketPolicyInput, ...func(*s3.Options)) (*s3.DeleteBucketPolicyOutput, error) {
	m.deletes++
	m.policy = ""
	return &s3.DeleteBucketPolicyOutput{}, nil
}

func blocksEverything(c *s3types.PublicAccessBlockConfiguration) bool {
	return c != nil && sdkaws.ToBool(c.BlockPublicAcls) && sdkaws.ToBool(c.BlockPublicPolicy) &&
		sdkaws.ToBool(c.IgnorePublicAcls) && sdkaws.ToBool(c.RestrictPublicBuckets)
}

func policyWith(statements ...string) string {
	return `{"Version":"2012-10-17","Statement":[` + strings.Join(statements, ",") + `]}`
}

const (
	s3mGrantFolder = `{"Sid":"s3m-public-folder","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/folder/*"}`
	privateGrant   = `{"Sid":"team","Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/*"}`
)

func TestPublicPrefixRejectsWideningPrefixes(t *testing.T) {
	for _, prefix := range []string{"*", "a*/", "a?/", "${aws:username}/", "{x}/", "a\x1b/", "a\n/", "reports", "a/b"} {
		m := &publicS3{}
		err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", prefix, "")
		if !errors.Is(err, ErrInvalidPrefix) {
			t.Fatalf("%q: expected ErrInvalidPrefix, got %v", prefix, err)
		}
		if m.reads+len(m.blocks)+m.puts+m.deletes != 0 {
			t.Fatalf("%q: rejected prefix still reached S3", prefix)
		}
	}
	for _, prefix := range []string{"", "reports/", "a/b/"} {
		m := &publicS3{}
		if err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", prefix, ""); err != nil {
			t.Fatalf("%q must be accepted: %v", prefix, err)
		}
	}
}

func TestPublicRefusesForeignPublicStatements(t *testing.T) {
	for name, foreign := range map[string]string{
		"star principal":  `{"Sid":"LegacyWebsite","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/*"}`,
		"aws star":        `{"Effect":"Allow","Principal":{"AWS":["*"]},"Action":"s3:ListBucket","Resource":"arn:aws:s3:::bucket"}`,
		"s3m sid, wider":  `{"Sid":"s3m-public-other","Effect":"Allow","Principal":"*","Action":"s3:*","Resource":"arn:aws:s3:::bucket/*"}`,
		"s3m sid, cond":   `{"Sid":"s3m-public-other","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/other/*","Condition":{"Bool":{"aws:SecureTransport":"true"}}}`,
		"not principal":   `{"Sid":"Everyone","Effect":"Allow","NotPrincipal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/*"}`,
		"same sid, wider": `{"Sid":"s3m-public-folder","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/*"}`,
		// Grants an older s3m wrote for prefixes it now refuses. Their
		// resources match their Sids, but they are no longer s3m's own.
		"legacy wildcard":     `{"Sid":"s3m-public-*","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/**"}`,
		"legacy wildcard dir": `{"Sid":"s3m-public-*","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/*/*"}`,
		"legacy variable":     `{"Sid":"s3m-public-${aws:username}","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/${aws:username}/*"}`,
	} {
		t.Run(name, func(t *testing.T) {
			before := policyWith(privateGrant, foreign)
			m := &publicS3{policy: before}
			err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "folder/", "")
			var typed *ForeignPublicStatementsError
			if !errors.Is(err, ErrForeignPublicStatements) || !errors.As(err, &typed) || len(typed.Sids) != 1 {
				t.Fatalf("expected ErrForeignPublicStatements naming one statement, got %v", err)
			}
			if len(m.blocks) != 0 || m.puts != 0 || m.policy != before {
				t.Fatalf("public settings changed: blocks=%d puts=%d", len(m.blocks), m.puts)
			}
		})
	}
	m := &publicS3{policy: policyWith(`{"Sid":"LegacyWebsite","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/*"}`)}
	err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "folder/", "")
	if err == nil || !strings.Contains(err.Error(), "LegacyWebsite") {
		t.Fatalf("error must name the statement: %v", err)
	}
}

func TestPublicAllowsOwnGrantsAndDenies(t *testing.T) {
	deny := `{"Sid":"NoDelete","Effect":"Deny","Principal":"*","Action":"s3:DeleteObject","Resource":"arn:aws:s3:::bucket/*"}`
	legacy := `{"Sid":"s3m-public-old","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/old*"}`
	m := &publicS3{policy: policyWith(s3mGrantFolder, legacy, deny, privateGrant)}
	if err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "new/", ""); err != nil {
		t.Fatalf("own grants and denials must not block: %v", err)
	}
	if !strings.Contains(m.policy, `"arn:aws:s3:::bucket/new/*"`) {
		t.Fatalf("grant missing: %s", m.policy)
	}
}

func TestPublicGrantUsesCallerPartition(t *testing.T) {
	m := &publicS3{}
	c := &Client{S3: m, CallerARN: "arn:aws-us-gov:iam::123456789012:user/admin"}
	if err := c.SetPrefixPublic(context.Background(), "bucket", "folder/", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.policy, `"arn:aws-us-gov:s3:::bucket/folder/*"`) {
		t.Fatalf("grant must use the caller partition: %s", m.policy)
	}
	access, err := c.GetPrefixAccessStatus(context.Background(), "bucket", "", []string{"folder/"})
	if err != nil || !access[0].IsPublic {
		t.Fatalf("status must recognise its own grant: %+v, %v", access, err)
	}
}

func TestRemovingLastPublicGrantRetightensBlock(t *testing.T) {
	m := &publicS3{policy: policyWith(privateGrant, s3mGrantFolder)}
	removed, err := (&Client{S3: m}).RemovePublicGrant(context.Background(), "bucket", "folder/", "")
	if err != nil || !removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	if len(m.blocks) != 1 || !blocksEverything(m.blocks[0]) {
		t.Fatalf("public access block must be re-tightened, got %v", m.blocks)
	}
	if strings.Contains(m.policy, "s3m-public-folder") || !strings.Contains(m.policy, `"team"`) {
		t.Fatalf("wrong statements kept: %s", m.policy)
	}
}

func TestRemovingGrantKeepsBlockWhileOtherPublicGrantsRemain(t *testing.T) {
	other := `{"Sid":"s3m-public-other","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/other/*"}`
	m := &publicS3{policy: policyWith(s3mGrantFolder, other)}
	removed, err := (&Client{S3: m}).RemovePublicGrant(context.Background(), "bucket", "folder/", "")
	if err != nil || !removed || len(m.blocks) != 0 {
		t.Fatalf("removed=%v err=%v blocks=%d; other public grant must keep working", removed, err, len(m.blocks))
	}
}

func TestRemovePublicGrantReportsNoMatch(t *testing.T) {
	for _, policy := range []string{"", policyWith(privateGrant), policyWith(s3mGrantFolder)} {
		m := &publicS3{policy: policy}
		removed, err := (&Client{S3: m}).RemovePublicGrant(context.Background(), "bucket", "missing/", "")
		if err != nil || removed || len(m.blocks)+m.puts+m.deletes != 0 {
			t.Fatalf("no grant: removed=%v err=%v writes=%d", removed, err, len(m.blocks)+m.puts+m.deletes)
		}
	}
}

// A statement s3m did not write exactly must not count as s3m's public grant
// in the status either, or the status says PUBLIC for a folder that
// SetPrefixPublic then refuses as foreign.
// A folder whose s3m statement was edited outside s3m is still public. It
// must read as public and customised, never as private, and the grant can
// still be removed by its Sid.
func TestPrefixStatusShowsCustomisedGrantsAsPublic(t *testing.T) {
	shapes := map[string]string{
		"extra action":    `{"Sid":"s3m-public-folder","Effect":"Allow","Principal":"*","Action":["s3:GetObject","s3:PutObject"],"Resource":"arn:aws:s3:::bucket/folder/*"}`,
		"second resource": `{"Sid":"s3m-public-folder","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":["arn:aws:s3:::bucket/folder/*","arn:aws:s3:::bucket/*"]}`,
		"condition":       `{"Sid":"s3m-public-folder","Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bucket/folder/*","Condition":{"IpAddress":{"aws:SourceIp":"192.0.2.0/24"}}}`,
	}
	for name, statement := range shapes {
		t.Run(name, func(t *testing.T) {
			c := &Client{S3: &publicS3{policy: policyWith(statement)}}
			access, err := c.GetPrefixAccessStatus(context.Background(), "bucket", "", []string{"folder/"})
			if err != nil || len(access) != 1 {
				t.Fatalf("%+v %v", access, err)
			}
			if !access[0].IsPublic || !access[0].Customised {
				t.Fatalf("want public and customised, got %+v", access[0])
			}
			// SetPrefixPublic still refuses to overwrite it.
			if err := c.SetPrefixPublic(context.Background(), "bucket", "folder/", ""); !errors.Is(err, ErrForeignPublicStatements) {
				t.Fatalf("SetPrefixPublic: %v", err)
			}
			// Removal by Sid still works.
			removed, err := c.RemovePublicGrants(context.Background(), "bucket", []string{"folder/"}, "")
			if err != nil || len(removed) != 1 {
				t.Fatalf("RemovePublicGrants: %v %v", removed, err)
			}
		})
	}
	m := &publicS3{policy: policyWith(s3mGrantFolder)}
	access, err := (&Client{S3: m}).GetPrefixAccessStatus(context.Background(), "bucket", "", []string{"folder/"})
	if err != nil || !access[0].IsPublic || access[0].Customised {
		t.Fatalf("s3m's own grant: %+v %v", access, err)
	}
}
