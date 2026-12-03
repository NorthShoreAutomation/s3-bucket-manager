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

func TestReadBucketPolicyDenialIsPolicyUnreadable(t *testing.T) {
	denied := sdkErr("S3", "GetBucketPolicy", 403, "AccessDenied", "Access Denied")
	c := &Client{S3: &mockS3{getBucketPolicyErr: denied}}
	_, _, err := c.readBucketPolicy(context.Background(), "bucket", "")
	if !errors.Is(err, ErrPolicyUnreadable) {
		t.Fatalf("denial not marked unreadable: %v", err)
	}
	if !errors.Is(err, denied) {
		t.Fatalf("original error lost: %v", err)
	}
}

func TestReadBucketPolicyOtherFailuresAreNotPolicyUnreadable(t *testing.T) {
	for name, err := range map[string]error{
		"throttled": sdkErr("S3", "GetBucketPolicy", 503, "SlowDown", "Reduce your request rate"),
		"plain":     errors.New("connection reset"),
	} {
		t.Run(name, func(t *testing.T) {
			c := &Client{S3: &mockS3{getBucketPolicyErr: err}}
			_, _, got := c.readBucketPolicy(context.Background(), "bucket", "")
			if got == nil || errors.Is(got, ErrPolicyUnreadable) {
				t.Fatalf("got %v", got)
			}
		})
	}
	c := &Client{S3: &mockS3{getBucketPolicyErr: &smithy.GenericAPIError{Code: "NoSuchBucketPolicy"}}}
	if _, exists, err := c.readBucketPolicy(context.Background(), "bucket", ""); err != nil || exists {
		t.Fatalf("missing policy: exists=%v err=%v", exists, err)
	}
}

func TestPrefixAccessStatusDeniedReturnsUnknownEntries(t *testing.T) {
	denied := sdkErr("S3", "GetBucketPolicy", 403, "AccessDenied", "Access Denied")
	c := &Client{S3: &mockS3{getBucketPolicyErr: denied}}
	access, err := c.GetPrefixAccessStatus(context.Background(), "bucket", "", []string{"", "a/", "b/"})
	if !errors.Is(err, ErrPolicyUnreadable) {
		t.Fatalf("expected ErrPolicyUnreadable, got %v", err)
	}
	if len(access) != 3 {
		t.Fatalf("prefixes lost: %+v", access)
	}
	for i, want := range []string{"", "a/", "b/"} {
		if access[i].Prefix != want || access[i].Known || access[i].IsPublic {
			t.Fatalf("entry %d: %+v", i, access[i])
		}
	}
}

func TestPrefixAccessStatusReadableIsKnown(t *testing.T) {
	c := &Client{S3: &mockS3{getBucketPolicyErr: &smithy.GenericAPIError{Code: "NoSuchBucketPolicy"}}}
	access, err := c.GetPrefixAccessStatus(context.Background(), "bucket", "", []string{"a/"})
	if err != nil || len(access) != 1 || !access[0].Known || access[0].IsPublic {
		t.Fatalf("got %+v / %v", access, err)
	}
}

func TestPrefixAccessStatusOtherFailureReturnsNoEntries(t *testing.T) {
	c := &Client{S3: &mockS3{getBucketPolicyErr: errors.New("connection reset")}}
	access, err := c.GetPrefixAccessStatus(context.Background(), "bucket", "", []string{"a/"})
	if err == nil || errors.Is(err, ErrPolicyUnreadable) || len(access) != 0 {
		t.Fatalf("got %+v / %v", access, err)
	}
}

func TestSetPrefixesPrivateUnreadableIsPolicyUnreadable(t *testing.T) {
	m := &policySafeS3{mockS3: mockS3{getBucketPolicyErr: sdkErr("S3", "GetBucketPolicy", 403, "AccessDenied", "Access Denied")}}
	c := &Client{S3: m}
	err := c.SetPrefixesPrivate(context.Background(), "bucket", []string{"a/"}, "")
	if !errors.Is(err, ErrPolicyUnreadable) || m.blocks+m.puts+m.deletes != 0 {
		t.Fatalf("err=%v writes=%d", err, m.blocks+m.puts+m.deletes)
	}
}

// rollbackS3 records public access block writes for rollback tests.
type rollbackS3 struct {
	mockS3
	blockWrites  []*s3types.PublicAccessBlockConfiguration
	blockErrs    []error // per PutPublicAccessBlock call; nil entries succeed
	blockDeletes int
	deleteErr    error
}

func (m *rollbackS3) PutPublicAccessBlock(_ context.Context, in *s3.PutPublicAccessBlockInput, _ ...func(*s3.Options)) (*s3.PutPublicAccessBlockOutput, error) {
	call := len(m.blockWrites)
	m.blockWrites = append(m.blockWrites, in.PublicAccessBlockConfiguration)
	if call < len(m.blockErrs) && m.blockErrs[call] != nil {
		return nil, m.blockErrs[call]
	}
	return &s3.PutPublicAccessBlockOutput{}, nil
}

func (m *rollbackS3) DeletePublicAccessBlock(context.Context, *s3.DeletePublicAccessBlockInput, ...func(*s3.Options)) (*s3.DeletePublicAccessBlockOutput, error) {
	m.blockDeletes++
	return &s3.DeletePublicAccessBlockOutput{}, m.deleteErr
}

func (m *rollbackS3) PutBucketPolicy(context.Context, *s3.PutBucketPolicyInput, ...func(*s3.Options)) (*s3.PutBucketPolicyOutput, error) {
	m.putBucketPolicyCalls++
	return nil, m.putBucketPolicyErr
}

func allBlocked() *s3types.PublicAccessBlockConfiguration {
	return &s3types.PublicAccessBlockConfiguration{BlockPublicAcls: sdkaws.Bool(true), BlockPublicPolicy: sdkaws.Bool(true), IgnorePublicAcls: sdkaws.Bool(true), RestrictPublicBuckets: sdkaws.Bool(true)}
}

func newRollbackS3() *rollbackS3 {
	return &rollbackS3{mockS3: mockS3{
		getBucketPolicyErr:         &smithy.GenericAPIError{Code: "NoSuchBucketPolicy"},
		getPublicAccessBlockOutput: &s3.GetPublicAccessBlockOutput{PublicAccessBlockConfiguration: allBlocked()},
		putBucketPolicyErr:         sdkErr("S3", "PutBucketPolicy", 403, "AccessDenied", "Access Denied"),
	}}
}

func TestSetPrefixPublicRestoresBlockWhenGrantFails(t *testing.T) {
	m := newRollbackS3()
	err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "folder/", "")
	if err == nil || !errors.Is(err, m.putBucketPolicyErr) {
		t.Fatalf("grant failure not reported: %v", err)
	}
	if len(m.blockWrites) != 2 {
		t.Fatalf("expected loosen then restore, got %d block writes", len(m.blockWrites))
	}
	restored := m.blockWrites[1]
	if !sdkaws.ToBool(restored.BlockPublicAcls) || !sdkaws.ToBool(restored.BlockPublicPolicy) || !sdkaws.ToBool(restored.IgnorePublicAcls) || !sdkaws.ToBool(restored.RestrictPublicBuckets) {
		t.Fatalf("restore did not use previous settings: %+v", restored)
	}
	if !strings.Contains(err.Error(), "not applied") || !strings.Contains(err.Error(), "restored") {
		t.Fatalf("both outcomes not reported: %v", err)
	}
	var loosened *PublicSettingsLoosenedError
	if errors.As(err, &loosened) {
		t.Fatal("a restored rollback reported loosened settings")
	}
}

func TestSetPrefixPublicReportsFailedRestore(t *testing.T) {
	m := newRollbackS3()
	restoreErr := errors.New("restore denied")
	m.blockErrs = []error{nil, restoreErr}
	err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "folder/", "")
	if !errors.Is(err, m.putBucketPolicyErr) || !errors.Is(err, restoreErr) {
		t.Fatalf("errors not joined: %v", err)
	}
	if !strings.Contains(err.Error(), "could not be restored") {
		t.Fatalf("failed restore not reported: %v", err)
	}
	var loosened *PublicSettingsLoosenedError
	if !errors.As(err, &loosened) || loosened.Prefix != "folder/" {
		t.Fatalf("failed restore is not typed: %#v", err)
	}
}

func TestSetPrefixPublicDeletesBlockWhenNoneExisted(t *testing.T) {
	m := newRollbackS3()
	m.getPublicAccessBlockOutput = nil
	m.getPublicAccessBlockErr = &smithy.GenericAPIError{Code: "NoSuchPublicAccessBlockConfiguration"}
	err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "folder/", "")
	if err == nil || !strings.Contains(err.Error(), "restored") {
		t.Fatalf("restore not reported: %v", err)
	}
	if m.blockDeletes != 1 || len(m.blockWrites) != 1 {
		t.Fatalf("expected one loosen and one delete, got writes=%d deletes=%d", len(m.blockWrites), m.blockDeletes)
	}
}

func TestSetPrefixPublicDeleteRestoreFailureIsJoined(t *testing.T) {
	m := newRollbackS3()
	m.getPublicAccessBlockOutput = nil
	m.getPublicAccessBlockErr = &smithy.GenericAPIError{Code: "NoSuchPublicAccessBlockConfiguration"}
	m.deleteErr = errors.New("delete denied")
	err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "folder/", "")
	if !errors.Is(err, m.putBucketPolicyErr) || !errors.Is(err, m.deleteErr) {
		t.Fatalf("errors not joined: %v", err)
	}
}

func TestSetPrefixPublicUnknownPreviousBlockIsReported(t *testing.T) {
	m := newRollbackS3()
	m.getPublicAccessBlockOutput = nil
	m.getPublicAccessBlockErr = sdkErr("S3", "GetPublicAccessBlock", 403, "AccessDenied", "Access Denied")
	err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "folder/", "")
	if err == nil || !errors.Is(err, m.putBucketPolicyErr) {
		t.Fatalf("grant failure not reported: %v", err)
	}
	if len(m.blockWrites) != 1 || m.blockDeletes != 0 {
		t.Fatalf("guessed a restore without knowing previous settings: writes=%d deletes=%d", len(m.blockWrites), m.blockDeletes)
	}
	if !strings.Contains(err.Error(), "changed") {
		t.Fatalf("loosened settings not reported: %v", err)
	}
	var loosened *PublicSettingsLoosenedError
	if !errors.As(err, &loosened) {
		t.Fatalf("unrestored settings are not typed: %#v", err)
	}
}

func TestSetPrefixPublicSuccessDoesNotRestore(t *testing.T) {
	m := newRollbackS3()
	m.putBucketPolicyErr = nil
	if err := (&Client{S3: m}).SetPrefixPublic(context.Background(), "bucket", "folder/", ""); err != nil {
		t.Fatal(err)
	}
	if len(m.blockWrites) != 1 || m.blockDeletes != 0 || m.putBucketPolicyCalls != 1 {
		t.Fatalf("writes=%d deletes=%d puts=%d", len(m.blockWrites), m.blockDeletes, m.putBucketPolicyCalls)
	}
}
