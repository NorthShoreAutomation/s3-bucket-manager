package aws

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws/retry"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// sdkErr builds the error shape the AWS SDK returns for a failed call:
// OperationError -> awshttp.ResponseError -> smithyhttp.ResponseError -> API error.
// An empty code yields a body-less response with no API error.
func sdkErr(service, op string, status int, code, message string) error {
	var inner error
	if code != "" || message != "" {
		inner = &smithy.GenericAPIError{Code: code, Message: message}
	} else {
		inner = errors.New("http response body was empty")
	}
	return &smithy.OperationError{
		ServiceID:     service,
		OperationName: op,
		Err: &awshttp.ResponseError{
			RequestID: "4442587FB7D0A2F9",
			ResponseError: &smithyhttp.ResponseError{
				Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status, Header: http.Header{}}},
				Err:      inner,
			},
		},
	}
}

func withRegionHeader(err error, region string) error {
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) {
		re.Response.Header.Set("X-Amz-Bucket-Region", region)
	}
	return err
}

const (
	explicitDenyMsg = "User: arn:aws:iam::123456789012:user/uploader is not authorized to perform: s3:GetBucketPolicy on resource: \"arn:aws:s3:::acme-drop\" with an explicit deny in an identity-based policy"
	kmsMsg          = "User: arn:aws:iam::123456789012:user/uploader is not authorized to perform: kms:Decrypt on resource: arn:aws:kms:us-east-1:123456789012:key/abcd because no identity-based policy allows the kms:Decrypt action"
	bpaMsg          = "User: arn:aws:iam::123456789012:user/admin is not authorized to perform: s3:PutBucketPolicy on resource: \"arn:aws:s3:::acme-drop\" because public policies are blocked by the BlockPublicPolicy block public access setting."
	scpMsg          = "User: arn:aws:iam::123456789012:user/uploader is not authorized to perform: s3:DeleteObject on resource: \"arn:aws:s3:::acme-drop/a.txt\" with an explicit deny in a service control policy"
	boundaryMsg     = "User: arn:aws:iam::123456789012:user/uploader is not authorized to perform: iam:ListUsers on resource: arn:aws:iam::123456789012:user/ because no permissions boundary allows the iam:ListUsers action"
)

type explainCase struct {
	name     string
	err      error
	kind     Kind
	service  string
	op       string
	action   string
	reason   DenyReason
	code     string
	resource string
}

func explainCases() []explainCase {
	return []explainCase{
		{name: "explicit deny", err: sdkErr("S3", "GetBucketPolicy", 403, "AccessDenied", explicitDenyMsg),
			kind: KindDenied, service: "S3", op: "GetBucketPolicy", action: "s3:GetBucketPolicy", reason: ReasonExplicitDeny, code: "AccessDenied", resource: "arn:aws:s3:::acme-drop"},
		{name: "iam access denied exception", err: sdkErr("IAM", "ListUsers", 403, "AccessDeniedException", "not authorized"),
			kind: KindDenied, service: "IAM", op: "ListUsers", action: "iam:ListUsers", code: "AccessDeniedException"},
		{name: "cloudwatch access denied", err: sdkErr("CloudWatch", "GetMetricStatistics", 403, "AccessDenied", "User is not authorized"),
			kind: KindDenied, service: "CloudWatch", op: "GetMetricStatistics", action: "cloudwatch:GetMetricStatistics", code: "AccessDenied"},
		{name: "bare forbidden on head", err: sdkErr("S3", "HeadObject", 403, "Forbidden", "Forbidden"),
			kind: KindDenied, service: "S3", op: "HeadObject", action: "s3:GetObject", code: "Forbidden"},
		{name: "403 without code", err: sdkErr("S3", "ListObjectsV2", 403, "", ""),
			kind: KindDenied, service: "S3", op: "ListObjectsV2", action: "s3:ListBucket"},
		{name: "kms decrypt", err: sdkErr("S3", "GetObject", 403, "AccessDenied", kmsMsg),
			kind: KindDenied, service: "S3", op: "GetObject", action: "kms:Decrypt", code: "AccessDenied", resource: "arn:aws:kms:us-east-1:123456789012:key/abcd"},
		{name: "block public access", err: sdkErr("S3", "PutBucketPolicy", 403, "AccessDenied", bpaMsg),
			kind: KindDenied, service: "S3", op: "PutBucketPolicy", action: "s3:PutBucketPolicy", reason: ReasonBlockPublicAccess, code: "AccessDenied", resource: "arn:aws:s3:::acme-drop"},
		{name: "service control policy", err: sdkErr("S3", "DeleteObject", 403, "AccessDenied", scpMsg),
			kind: KindDenied, service: "S3", op: "DeleteObject", action: "s3:DeleteObject", reason: ReasonSCP, code: "AccessDenied", resource: "arn:aws:s3:::acme-drop/a.txt"},
		{name: "permissions boundary", err: sdkErr("IAM", "ListUsers", 403, "AccessDenied", boundaryMsg),
			kind: KindDenied, service: "IAM", op: "ListUsers", action: "iam:ListUsers", reason: ReasonBoundary, code: "AccessDenied", resource: "arn:aws:iam::123456789012:user/"},
		{name: "list buckets denied", err: sdkErr("S3", "ListBuckets", 403, "AccessDenied", "Access Denied"),
			kind: KindDenied, service: "S3", op: "ListBuckets", action: "s3:ListAllMyBuckets", code: "AccessDenied"},
		{name: "expired token", err: sdkErr("STS", "GetCallerIdentity", 403, "ExpiredToken", "The security token included in the request is expired"),
			kind: KindCredentials, service: "STS", op: "GetCallerIdentity", action: "sts:GetCallerIdentity", code: "ExpiredToken"},
		{name: "invalid access key", err: sdkErr("S3", "ListObjectsV2", 403, "InvalidAccessKeyId", "The AWS Access Key Id you provided does not exist in our records."),
			kind: KindCredentials, service: "S3", op: "ListObjectsV2", action: "s3:ListBucket", code: "InvalidAccessKeyId"},
		{name: "signature mismatch", err: sdkErr("S3", "PutObject", 403, "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided."),
			kind: KindCredentials, service: "S3", op: "PutObject", action: "s3:PutObject", code: "SignatureDoesNotMatch"},
		{name: "invalid client token", err: sdkErr("IAM", "ListUsers", 403, "InvalidClientTokenId", "The security token included in the request is invalid."),
			kind: KindCredentials, service: "IAM", op: "ListUsers", action: "iam:ListUsers", code: "InvalidClientTokenId"},
		{name: "archived object", err: sdkErr("S3", "GetObject", 403, "InvalidObjectState", "The operation is not valid for the object's storage class"),
			kind: KindOther, service: "S3", op: "GetObject", action: "s3:GetObject", code: "InvalidObjectState"},
		{name: "permanent redirect", err: sdkErr("S3", "ListObjectsV2", 301, "PermanentRedirect", "The bucket you are attempting to access must be addressed using the specified endpoint."),
			kind: KindWrongRegion, service: "S3", op: "ListObjectsV2", action: "s3:ListBucket", code: "PermanentRedirect"},
		{name: "301 without code", err: withRegionHeader(sdkErr("S3", "HeadObject", 301, "", ""), "eu-west-1"),
			kind: KindWrongRegion, service: "S3", op: "HeadObject", action: "s3:GetObject"},
		{name: "moved permanently on head", err: sdkErr("S3", "HeadObject", 301, "MovedPermanently", "Moved Permanently"),
			kind: KindWrongRegion, service: "S3", op: "HeadObject", action: "s3:GetObject", code: "MovedPermanently"},
		{name: "slow down", err: sdkErr("S3", "PutObject", 503, "SlowDown", "Please reduce your request rate."),
			kind: KindThrottled, service: "S3", op: "PutObject", action: "s3:PutObject", code: "SlowDown"},
		{name: "max attempts throttling", err: &smithy.OperationError{ServiceID: "IAM", OperationName: "ListUserTags",
			Err: &retry.MaxAttemptsError{Attempt: 3, Err: sdkErr("IAM", "ListUserTags", 400, "Throttling", "Rate exceeded").(*smithy.OperationError).Err}},
			kind: KindThrottled, service: "IAM", op: "ListUserTags", action: "iam:ListUserTags", code: "Throttling"},
		{name: "precondition failed", err: sdkErr("S3", "PutObject", 412, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold"),
			kind: KindPrecondition, service: "S3", op: "PutObject", action: "s3:PutObject", code: "PreconditionFailed"},
		{name: "conditional conflict", err: sdkErr("S3", "CompleteMultipartUpload", 409, "ConditionalRequestConflict", "A conflicting operation occurred."),
			kind: KindPrecondition, service: "S3", op: "CompleteMultipartUpload", action: "s3:PutObject", code: "ConditionalRequestConflict"},
		{name: "plain error", err: errors.New("dial tcp: connection refused"), kind: KindOther},
	}
}

func checkFailure(t *testing.T, f *Failure, tc explainCase) {
	t.Helper()
	if f == nil {
		t.Fatal("Explain returned nil for a non-nil error")
	}
	if f.Kind != tc.kind {
		t.Errorf("Kind = %v, want %v", f.Kind, tc.kind)
	}
	if f.Service != tc.service {
		t.Errorf("Service = %q, want %q", f.Service, tc.service)
	}
	if f.Op != tc.op {
		t.Errorf("Op = %q, want %q", f.Op, tc.op)
	}
	if f.Action != tc.action {
		t.Errorf("Action = %q, want %q", f.Action, tc.action)
	}
	if f.Reason != tc.reason {
		t.Errorf("Reason = %v, want %v", f.Reason, tc.reason)
	}
	if f.Code != tc.code {
		t.Errorf("Code = %q, want %q", f.Code, tc.code)
	}
	if f.Resource != tc.resource {
		t.Errorf("Resource = %q, want %q", f.Resource, tc.resource)
	}
	if !errors.Is(f, tc.err) && f.Err != tc.err {
		t.Errorf("Failure does not wrap the original error")
	}
}

func TestExplainClassifiesAWSFailures(t *testing.T) {
	for _, tc := range explainCases() {
		t.Run(tc.name, func(t *testing.T) {
			f := Explain(tc.err)
			checkFailure(t, f, tc)
			if f.Error() != tc.err.Error() {
				t.Errorf("Error() = %q, want original text %q", f.Error(), tc.err.Error())
			}
		})
	}
}

func TestExplainSeesThroughWrapping(t *testing.T) {
	for _, tc := range explainCases() {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := fmt.Errorf("could not open bucket: %w", fmt.Errorf("listing: %w", tc.err))
			f := Explain(wrapped)
			if f == nil {
				t.Fatal("nil Failure")
			}
			if f.Kind != tc.kind || f.Action != tc.action || f.Op != tc.op || f.Reason != tc.reason || f.Code != tc.code {
				t.Errorf("wrapped classification = %+v, want kind %v action %q op %q", f, tc.kind, tc.action, tc.op)
			}
			if !errors.Is(f, tc.err) {
				t.Errorf("Failure does not wrap the original error")
			}
		})
	}
}

func TestExplainNil(t *testing.T) {
	if f := Explain(nil); f != nil {
		t.Fatalf("Explain(nil) = %+v, want nil", f)
	}
	if m := Message(nil); m != "" {
		t.Fatalf("Message(nil) = %q, want empty", m)
	}
}

func TestExplainIsIdempotent(t *testing.T) {
	f := Explain(sdkErr("S3", "HeadObject", 403, "Forbidden", "Forbidden"))
	if got := Explain(f); got != f {
		t.Fatalf("Explain(*Failure) returned a different value")
	}
	if got := Explain(fmt.Errorf("upload check: %w", f)); got != f {
		t.Fatalf("Explain(wrapped *Failure) returned a different value")
	}
}

func TestFailureUnwrap(t *testing.T) {
	base := sdkErr("S3", "GetObject", 403, "AccessDenied", "Access Denied")
	f := Explain(base)
	if f.Unwrap() != base {
		t.Fatal("Unwrap did not return the original error")
	}
	var apiErr smithy.APIError
	if !errors.As(f, &apiErr) || apiErr.ErrorCode() != "AccessDenied" {
		t.Fatal("errors.As cannot reach the API error through Failure")
	}
}

func TestKindString(t *testing.T) {
	want := map[Kind]string{
		KindOther:        "other",
		KindDenied:       "denied",
		KindCredentials:  "credentials",
		KindWrongRegion:  "wrong region",
		KindThrottled:    "throttled",
		KindPrecondition: "precondition",
	}
	for k, s := range want {
		if k.String() != s {
			t.Errorf("%d.String() = %q, want %q", int(k), k.String(), s)
		}
	}
	var zero Kind
	if zero != KindOther {
		t.Error("zero Kind must be KindOther")
	}
}

var (
	twelveDigits = regexp.MustCompile(`\d{12}`)
	leakMarkers  = []string{"RequestID", "HostID", "arn:aws", "api error", "StatusCode"}
)

func TestMessageIsPlainAndShort(t *testing.T) {
	cases := explainCases()
	cases = append(cases, explainCase{name: "raw response text", err: errors.New(
		"operation error S3: GetObject, https response error StatusCode: 500, RequestID: ABC, HostID: xyz/123=, api error InternalError: We encountered an internal error for arn:aws:s3:::acme-drop in 123456789012")})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := Message(tc.err)
			if msg == "" {
				t.Fatal("empty message")
			}
			if strings.ContainsAny(msg, "\r\n") {
				t.Errorf("message spans lines: %q", msg)
			}
			for _, marker := range leakMarkers {
				if strings.Contains(msg, marker) {
					t.Errorf("message %q contains %q", msg, marker)
				}
			}
			if twelveDigits.MatchString(msg) {
				t.Errorf("message %q contains a 12-digit number", msg)
			}
			if len([]rune(msg)) > 76 {
				t.Errorf("message is %d columns, want <= 76: %q", len([]rune(msg)), msg)
			}
			wrapped := fmt.Errorf("outer: %w", tc.err)
			if Explain(tc.err).Kind != KindOther && Message(wrapped) != msg {
				t.Errorf("wrapped message %q differs from %q", Message(wrapped), msg)
			}
		})
	}
}

func TestMessageWording(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"denied list", sdkErr("S3", "ListObjectsV2", 403, "AccessDenied", "Access Denied"),
			"List files not permitted: these credentials lack s3:ListBucket."},
		{"denied policy", sdkErr("S3", "GetBucketPolicy", 403, "AccessDenied", explicitDenyMsg),
			"Read bucket policy not permitted: these credentials lack s3:GetBucketPolicy."},
		{"denied head", sdkErr("S3", "HeadObject", 403, "Forbidden", "Forbidden"),
			"Check file not permitted: these credentials lack s3:GetObject."},
		{"denied kms", sdkErr("S3", "GetObject", 403, "AccessDenied", kmsMsg),
			"Download not permitted: these credentials lack kms:Decrypt."},
		{"denied users", sdkErr("IAM", "ListUsers", 403, "AccessDeniedException", "not authorized"),
			"List users not permitted: these credentials lack iam:ListUsers."},
		{"denied unknown op", sdkErr("Glacier", "Thaw", 403, "AccessDenied", "Access Denied"),
			"Action not permitted with these credentials."},
		{"block public access", sdkErr("S3", "PutBucketPolicy", 403, "AccessDenied", bpaMsg),
			"Change bucket policy not permitted: Block Public Access prevents it."},
		{"credentials", sdkErr("STS", "GetCallerIdentity", 403, "ExpiredToken", "expired"),
			"AWS credentials are invalid or expired. Renew them and press r."},
		{"region known", withRegionHeader(sdkErr("S3", "HeadObject", 301, "", ""), "eu-west-1"),
			"This bucket is in eu-west-1."},
		{"region unknown", sdkErr("S3", "ListObjectsV2", 301, "PermanentRedirect", "addressed using the specified endpoint"),
			"This bucket is in another region."},
		{"throttled", sdkErr("S3", "PutObject", 503, "SlowDown", "Please reduce your request rate."),
			"AWS is throttling requests. Wait and press r."},
		{"precondition", sdkErr("S3", "PutObject", 412, "PreconditionFailed", "pre-conditions did not hold"),
			"The object changed during the upload check. Review and retry."},
		{"other api", sdkErr("S3", "GetObject", 403, "InvalidObjectState", "The operation is not valid for the object's storage class"),
			"Download failed: The operation is not valid for the object's storage class"},
		{"other plain", errors.New("dial tcp: connection refused"), "dial tcp: connection refused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Message(tt.err); got != tt.want {
				t.Errorf("Message() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMessageTruncatesLongOtherErrors(t *testing.T) {
	long := errors.New(strings.Repeat("something went wrong ", 20))
	msg := Message(long)
	if len([]rune(msg)) > 76 {
		t.Fatalf("message is %d columns: %q", len([]rune(msg)), msg)
	}
	if !strings.HasSuffix(msg, "...") {
		t.Fatalf("truncated message should end with an ellipsis: %q", msg)
	}
}

func TestMessageKeepsDeniedWithinWidthForLongActions(t *testing.T) {
	err := sdkErr("S3", "PutPublicAccessBlock", 403, "AccessDenied", "Access Denied")
	msg := Message(err)
	if len([]rune(msg)) > 76 {
		t.Fatalf("message is %d columns: %q", len([]rune(msg)), msg)
	}
	if !strings.Contains(msg, "s3:PutBucketPublicAccessBlock") {
		t.Fatalf("message should still name the action: %q", msg)
	}
}

func TestFailureFromS3Error(t *testing.T) {
	str := func(s string) *string { return &s }
	f := FailureFromS3Error("DeleteObjects", s3types.Error{Code: str("AccessDenied"), Key: str("reports/q1.csv"), Message: str("Access Denied")})
	if f.Kind != KindDenied || f.Action != "s3:DeleteObject" || f.Resource != "reports/q1.csv" || f.Code != "AccessDenied" || f.Op != "DeleteObjects" || f.Service != "S3" {
		t.Fatalf("unexpected failure %+v", f)
	}
	if Explain(f) != f {
		t.Fatal("Explain should return a Failure unchanged")
	}
	if got := Message(f); got != "Delete not permitted: these credentials lack s3:DeleteObject." {
		t.Fatalf("Message() = %q", got)
	}
	var apiErr smithy.APIError
	if !errors.As(f, &apiErr) || apiErr.ErrorCode() != "AccessDenied" {
		t.Fatal("per-key failure should expose its code through smithy.APIError")
	}

	other := FailureFromS3Error("DeleteObjects", s3types.Error{Code: str("InternalError"), Key: str("a"), Message: str("We encountered an internal error.")})
	if other.Kind != KindOther || other.Resource != "a" {
		t.Fatalf("unexpected failure %+v", other)
	}
	if other.Error() == "" {
		t.Fatal("empty error text")
	}

	empty := FailureFromS3Error("DeleteObjects", s3types.Error{})
	if empty == nil || empty.Err == nil || empty.Error() == "" {
		t.Fatalf("empty per-key error should still produce a usable Failure: %+v", empty)
	}
}

func TestIsAccessDeniedAcceptsForbidden(t *testing.T) {
	if !isAccessDenied(sdkErr("S3", "HeadObject", 403, "Forbidden", "Forbidden")) {
		t.Fatal("bare Forbidden should count as access denied")
	}
	if !isAccessDenied(&accessDeniedAPIError{code: "Forbidden"}) {
		t.Fatal("Forbidden API error should count as access denied")
	}
	if isAccessDenied(sdkErr("S3", "GetObject", 403, "InvalidObjectState", "archived")) {
		t.Fatal("InvalidObjectState is not a permission denial")
	}
	if isAccessDenied(nil) {
		t.Fatal("nil is not access denied")
	}
}

func TestDenyReasonString(t *testing.T) {
	want := map[DenyReason]string{
		ReasonNone:              "",
		ReasonExplicitDeny:      "explicit deny",
		ReasonSCP:               "service control policy",
		ReasonBoundary:          "permissions boundary",
		ReasonBlockPublicAccess: "Block Public Access",
	}
	for r, s := range want {
		if r.String() != s {
			t.Errorf("%d.String() = %q, want %q", int(r), r.String(), s)
		}
	}
}

func TestEveryOpHasActionAndVerb(t *testing.T) {
	for op, info := range ops {
		if info.action == "" || info.verb == "" || OpVerb(op) != info.verb {
			t.Errorf("%s: %+v", op, info)
		}
	}
}
