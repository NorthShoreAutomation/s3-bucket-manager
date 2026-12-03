package errtext

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/awstest"
)

// sdkErr builds the error shape the AWS SDK returns for a failed call,
// with a request ID. An empty code yields a body-less response.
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
	explicitDenyMsg = "User: arn:aws:iam::123456789012:user/uploader is not authorized to perform: s3:GetBucketPolicy on resource: \"arn:aws:s3:::example-bucket\" with an explicit deny in an identity-based policy"
	kmsMsg          = "User: arn:aws:iam::123456789012:user/uploader is not authorized to perform: kms:Decrypt on resource: arn:aws:kms:us-east-1:123456789012:key/abcd because no identity-based policy allows the kms:Decrypt action"
	bpaMsg          = "User: arn:aws:iam::123456789012:user/admin is not authorized to perform: s3:PutBucketPolicy on resource: \"arn:aws:s3:::example-bucket\" because public policies are blocked by the BlockPublicPolicy block public access setting."
)

func denied(service, op string) error {
	return sdkErr(service, op, 403, "AccessDenied", "Access Denied")
}

var (
	twelveDigits = regexp.MustCompile(`\d{12}`)
	leakMarkers  = []string{"RequestID", "HostID", "arn:aws", "api error", "StatusCode", "operation error", "4442587FB7D0A2F9"}
)

func assertPlain(t *testing.T, text string) {
	t.Helper()
	if strings.ContainsAny(text, "\r\n") {
		t.Errorf("text spans lines: %q", text)
	}
	for _, marker := range leakMarkers {
		if strings.Contains(text, marker) {
			t.Errorf("text %q contains %q", text, marker)
		}
	}
	if twelveDigits.MatchString(text) {
		t.Errorf("text %q contains a 12-digit number", text)
	}
}

func messageCases() map[string]error {
	return map[string]error{
		"explicit deny":   sdkErr("S3", "GetBucketPolicy", 403, "AccessDenied", explicitDenyMsg),
		"kms":             sdkErr("S3", "GetObject", 403, "AccessDenied", kmsMsg),
		"bpa":             sdkErr("S3", "PutBucketPolicy", 403, "AccessDenied", bpaMsg),
		"403 no code":     sdkErr("S3", "ListObjectsV2", 403, "", ""),
		"expired":         sdkErr("STS", "GetCallerIdentity", 403, "ExpiredToken", "expired"),
		"redirect":        withRegionHeader(sdkErr("S3", "HeadObject", 301, "", ""), "eu-west-1"),
		"slow down":       sdkErr("S3", "PutObject", 503, "SlowDown", "Please reduce your request rate."),
		"precondition":    sdkErr("S3", "PutObject", 412, "PreconditionFailed", "did not hold"),
		"archived":        sdkErr("S3", "GetObject", 403, "InvalidObjectState", "The operation is not valid for the object's storage class"),
		"not found":       sdkErr("S3", "HeadObject", 404, "NotFound", ""),
		"plain":           errors.New("dial tcp: connection refused"),
		"raw response":    errors.New("operation error S3: GetObject, https response error StatusCode: 500, RequestID: ABC, HostID: xyz/123=, api error InternalError: We encountered an internal error for arn:aws:s3:::example-bucket in 123456789012"),
		"long other text": errors.New(strings.Repeat("something went wrong ", 20)),
	}
}

func TestMessageIsPlainAndShort(t *testing.T) {
	for name, err := range messageCases() {
		t.Run(name, func(t *testing.T) {
			msg := Message(err, "press r")
			if msg == "" {
				t.Fatal("empty message")
			}
			assertPlain(t, msg)
			if len([]rune(msg)) > maxMessageCols {
				t.Errorf("message is %d columns, want <= %d: %q", len([]rune(msg)), maxMessageCols, msg)
			}
			wrapped := fmt.Errorf("outer: %w", err)
			if aws.Explain(err).Kind != aws.KindOther && Message(wrapped, "press r") != msg {
				t.Errorf("wrapped message %q differs from %q", Message(wrapped, "press r"), msg)
			}
		})
	}
	if Message(nil, "press r") != "" {
		t.Fatal("Message(nil) must be empty")
	}
}

func TestMessageWording(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"denied list", denied("S3", "ListObjectsV2"), "List files not permitted: these credentials lack s3:ListBucket."},
		{"denied policy", sdkErr("S3", "GetBucketPolicy", 403, "AccessDenied", explicitDenyMsg), "Read bucket policy not permitted: these credentials lack s3:GetBucketPolicy."},
		{"denied head", sdkErr("S3", "HeadObject", 403, "Forbidden", "Forbidden"), "Check file not permitted: these credentials lack s3:GetObject."},
		{"denied kms", sdkErr("S3", "GetObject", 403, "AccessDenied", kmsMsg), "Download not permitted: these credentials lack kms:Decrypt."},
		{"denied users", sdkErr("IAM", "ListUsers", 403, "AccessDeniedException", "not authorized"), "List users not permitted: these credentials lack iam:ListUsers."},
		{"denied unknown op", denied("Glacier", "Thaw"), "Action not permitted with these credentials."},
		{"block public access", sdkErr("S3", "PutBucketPolicy", 403, "AccessDenied", bpaMsg), "Change bucket policy not permitted: Block Public Access prevents it."},
		{"credentials", sdkErr("STS", "GetCallerIdentity", 403, "ExpiredToken", "expired"), "AWS credentials are invalid or expired. Renew them and press r."},
		{"region known", withRegionHeader(sdkErr("S3", "HeadObject", 301, "", ""), "eu-west-1"), "This bucket is in eu-west-1."},
		{"region malformed", withRegionHeader(sdkErr("S3", "HeadObject", 301, "", ""), "eu west 1;"), "This bucket is in another region."},
		{"region unknown", sdkErr("S3", "ListObjectsV2", 301, "PermanentRedirect", "addressed using the specified endpoint"), "This bucket is in another region."},
		{"throttled", sdkErr("S3", "PutObject", 503, "SlowDown", "Please reduce your request rate."), "AWS is throttling requests. Wait and press r."},
		{"precondition", sdkErr("S3", "PutObject", 412, "PreconditionFailed", "pre-conditions did not hold"), "The object changed during the upload check. Review and retry."},
		{"other api", sdkErr("S3", "GetObject", 403, "InvalidObjectState", "The operation is not valid for the object's storage class"), "Download failed: The operation is not valid for the object's storage class"},
		{"other plain", errors.New("dial tcp: connection refused"), "dial tcp: connection refused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Message(tt.err, "press r"); got != tt.want {
				t.Errorf("Message() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRetryHintIsAParameter(t *testing.T) {
	for _, err := range []error{
		sdkErr("STS", "GetCallerIdentity", 403, "ExpiredToken", "expired"),
		sdkErr("S3", "PutObject", 503, "SlowDown", "slow down"),
	} {
		got := Line(err, "retry")
		if !strings.HasSuffix(got, " and retry.") || strings.Contains(got, "press r") {
			t.Fatalf("CLI wording: %q", got)
		}
	}
}

func TestMessageTruncatesLongOtherErrors(t *testing.T) {
	msg := Message(errors.New(strings.Repeat("something went wrong ", 20)), "press r")
	if len([]rune(msg)) > maxMessageCols || !strings.HasSuffix(msg, "...") {
		t.Fatalf("message: %q", msg)
	}
}

func TestLineWideKeepsLongMessagesWhole(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("something went wrong ", 20))
	awsErr := &smithy.OperationError{ServiceID: "IAM", OperationName: "DeleteAccessKey", Err: &smithy.GenericAPIError{Code: "ServiceFailure", Message: long}}
	err := fmt.Errorf("could not delete user %q: %w", "alice", &aws.PartialUserDeletionError{Username: "alice", Step: "deleting access keys", Err: awsErr})
	if got := LineWide(awsErr, "retry"); !strings.Contains(got, long) {
		t.Fatalf("LineWide cut the message: %q", got)
	}
	if got := LineWide(err, "retry"); !strings.Contains(got, long) || !strings.Contains(got, "still exists") {
		t.Fatalf("LineWide cut a nested message: %q", got)
	}
	if got := Line(awsErr, "press r"); len([]rune(got)) > maxMessageCols {
		t.Fatalf("Line must keep the status-bar width: %q", got)
	}
}

func TestMessageKeepsDeniedWithinWidthForLongActions(t *testing.T) {
	msg := Message(denied("S3", "PutPublicAccessBlock"), "press r")
	if len([]rune(msg)) > maxMessageCols || !strings.Contains(msg, "s3:PutBucketPublicAccessBlock") {
		t.Fatalf("message: %q", msg)
	}
}

func TestMessageOfPerKeyFailure(t *testing.T) {
	code, key, text := "AccessDenied", "reports/q1.csv", "Access Denied"
	f := aws.FailureFromS3Error("DeleteObjects", s3types.Error{Code: &code, Key: &key, Message: &text})
	if got := Message(f, "press r"); got != "Delete not permitted: these credentials lack s3:DeleteObject." {
		t.Fatalf("Message() = %q", got)
	}
}

func TestLineKeepsS3mContext(t *testing.T) {
	putDenied := denied("IAM", "PutUserPolicy")
	cases := []struct {
		name string
		err  error
		want []string
	}{
		{"refresh progress", fmt.Errorf("refresh stopped at user %q after %d updated: %w", "bob", 2, putDenied),
			[]string{`refresh stopped at user "bob" after 2 updated: Grant user access not permitted`, "iam:PutUserPolicy"}},
		{"restated operation dropped", fmt.Errorf("could not set policy for user %q: %w", "bob", putDenied),
			[]string{"Grant user access not permitted: these credentials lack iam:PutUserPolicy."}},
		{"state after restated clause", fmt.Errorf("refresh stopped after 1 updated: %w", fmt.Errorf("could not set policy for user %q: %w", "bob", putDenied)),
			[]string{"refresh stopped after 1 updated: Grant user access not permitted"}},
		{"suffix kept", fmt.Errorf("could not upload %q: %w; multipart cleanup failed: disk full", "a.txt", denied("S3", "PutObject")),
			[]string{"Upload not permitted", "multipart cleanup failed: disk full"}},
		{"loosened", &aws.PublicSettingsLoosenedError{Prefix: "docs/", Err: fmt.Errorf("the requested grant for %q was not applied, and public access block settings could not be restored; they remain loosened: %w", "docs/",
			errors.Join(denied("S3", "PutBucketPolicy"), denied("S3", "DeletePublicAccessBlock")))},
			[]string{"remain loosened: Change bucket policy not permitted", "; Action not permitted"}},
		{"context around a typed error", fmt.Errorf("Cancellation requested. Refresh before retrying: %w", &aws.PartialUserCreationError{Username: "alice", Step: "access key creation", Err: errors.New("key response was empty")}),
			[]string{"Cancellation requested", `user "alice" was created`, "key response was empty"}},
		{"non-AWS wrap kept whole", fmt.Errorf("could not save credentials: %w", errors.New("disk full")),
			[]string{"could not save credentials: disk full"}},
		{"join", errors.Join(denied("S3", "DeleteObjects"), errors.New("local cleanup failed")),
			[]string{"Delete not permitted: these credentials lack s3:DeleteObject.; local cleanup failed"}},
		{"policy unreadable", fmt.Errorf("could not read bucket policy for %q: %w: %w", "b", aws.ErrPolicyUnreadable, denied("S3", "GetBucketPolicy")),
			[]string{"Bucket policy not readable with these credentials (s3:GetBucketPolicy)."}},
		{"destination unverifiable", fmt.Errorf("cannot check destination: %w: %w", aws.ErrDestinationUnverifiable, denied("S3", "HeadObject")),
			[]string{"Can't check the destination: Check file not permitted"}},
		{"iam access denied", fmt.Errorf("%w: %w", aws.ErrIAMAccessDenied, denied("IAM", "ListUsers")),
			[]string{"IAM access denied: current credentials cannot list users"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Line(c.err, "press r")
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("Line() = %q, want %q", got, w)
				}
			}
			assertPlain(t, got)
		})
	}
}

func TestLineTypedErrors(t *testing.T) {
	tagDenied := denied("IAM", "ListUserTags")
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"not managed", &aws.NotManagedUserError{Username: "bob"},
			`User "bob" is not managed by s3m (no s3m:managed=true tag), so nothing was changed.`},
		{"not confirmed", &aws.NotManagedUserError{Username: "bob", Err: tagDenied},
			`Could not confirm that user "bob" is managed by s3m, so nothing was changed: Read user tags not permitted: these credentials lack iam:ListUserTags.`},
		{"summary", &aws.SummaryError{What: "could not read tags", Count: 3, First: aws.Explain(tagDenied)},
			"could not read tags for 3 users: Read user tags not permitted: these credentials lack iam:ListUserTags."},
		{"summary of one", &aws.SummaryError{What: "could not read tags", Count: 1, First: aws.Explain(tagDenied)},
			"could not read tags for 1 user: Read user tags not permitted: these credentials lack iam:ListUserTags."},
		{"customised", &aws.CustomisedPolicyError{Username: "bob", Reasons: []string{`statement "x" was not written by s3m`}},
			`the s3m-bucket-access policy of user "bob" was changed outside s3m (statement "x" was not written by s3m), so s3m will not modify it. Customised policy — edit in IAM.`},
		{"foreign", &aws.ForeignPublicStatementsError{Bucket: "b", Sids: []string{`"Other"`}},
			`bucket "b" has public statements s3m did not write ("Other"); making a folder public would also activate them, so nothing was changed. Review the bucket policy in the S3 console.`},
		{"user creation", &aws.PartialUserCreationError{Username: "alice", Step: "access key creation", Err: denied("IAM", "CreateAccessKey")},
			`Done: user "alice" was created. Not done: access key creation failed. Create access key not permitted: these credentials lack iam:CreateAccessKey. Next: review the user in IAM before retrying. Creating it again will fail because it exists.`},
		{"user deletion", &aws.PartialUserDeletionError{Username: "alice", Step: "listing policies", Completed: []string{`removed policy "p"`}, Err: denied("IAM", "ListUserPolicies")},
			`Done: removed policy "p". Not done: stopped at listing policies. List user policies not permitted: credentials lack iam:ListUserPolicies. The user "alice" still exists. Next: fix the cause, then delete the user again.`},
		{"bucket creation", &aws.PartialBucketCreationError{Bucket: "example-bucket", Err: denied("S3", "PutPublicAccessBlock")},
			`Done: bucket "example-bucket" was created. Not done: public access setup failed. Change public settings not permitted: needs s3:PutBucketPublicAccessBlock. Next: inspect the bucket's public access settings before retrying.`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Line(c.err, "press r"); got != c.want {
				t.Errorf("Line() =\n%q\nwant\n%q", got, c.want)
			}
		})
	}
}

func TestPartialFindsWrappedOutcome(t *testing.T) {
	err := fmt.Errorf("outer: %w", &aws.PartialUserDeletionError{Username: "alice", Step: "deleting the user", Err: errors.New("boom")})
	o, ok := Partial(err, "press r")
	if !ok || o.Title != "Deletion stopped partway" || o.Done != "Done: nothing." || !strings.Contains(o.NotDone, `"alice" still exists`) {
		t.Fatalf("outcome %+v %v", o, ok)
	}
	if _, ok := Partial(errors.New("plain"), "press r"); ok {
		t.Fatal("a plain error is not partial")
	}
}

func TestLineNeverShowsIdentifiers(t *testing.T) {
	for name, err := range messageCases() {
		for _, wrapped := range []error{err,
			fmt.Errorf("stopped after 3 for arn:aws:iam::123456789012:user/alice: %w", err),
			&aws.PartialUserDeletionError{Username: "alice", Step: "s", Err: err},
			&aws.NotManagedUserError{Username: "alice", Err: err},
			errors.Join(err, errors.New("RequestID: ABC, then 123456789012")),
		} {
			t.Run(name, func(t *testing.T) { assertPlain(t, Line(wrapped, "press r")) })
		}
	}
	if Line(nil, "press r") != "" {
		t.Fatal("Line(nil) must be empty")
	}
}

func TestIsAWS(t *testing.T) {
	if !IsAWS(fmt.Errorf("x: %w", denied("S3", "ListBuckets"))) || !IsAWS(aws.Explain(denied("S3", "ListBuckets"))) {
		t.Fatal("wrapped SDK failures are AWS errors")
	}
	if IsAWS(errors.New("local")) {
		t.Fatal("a local error is not an AWS error")
	}
}

// Identifiers split across a %w boundary are caught once the line is
// assembled.
func TestLineScrubsIdentifiersAcrossWrapBoundaries(t *testing.T) {
	cases := map[string]error{
		"account": fmt.Errorf("account 1234%w", errors.New("56789012 is not allowed")),
		"arn":     fmt.Errorf("denied for arn:aws:%w", errors.New("iam::123456789012:user/alice")),
	}
	for name, err := range cases {
		got := Line(err, "retry")
		if strings.Contains(got, "123456789012") || strings.Contains(got, "56789012") || strings.Contains(got, "arn:aws") || strings.Contains(got, "user/alice") {
			t.Errorf("%s: identifier on screen: %q", name, got)
		}
	}
}

// Context wrapped around a sentinel's error survives; only the node that
// carries the sentinel gets the sentinel's wording.
func TestLineKeepsWrapperTextAroundSentinels(t *testing.T) {
	denied := &smithy.GenericAPIError{Code: "AccessDenied", Message: "denied"}
	cases := map[string]error{
		"iam":    fmt.Errorf("refresh stopped after 2 updated: %w", fmt.Errorf("%w: %w", aws.ErrIAMAccessDenied, denied)),
		"policy": fmt.Errorf("refresh stopped after 2 updated: %w", fmt.Errorf("could not read bucket policy for %q: %w: %w", "example-bucket", aws.ErrPolicyUnreadable, denied)),
		"dest":   fmt.Errorf("refresh stopped after 2 updated: %w", fmt.Errorf("cannot check destination %q: %w: %w", "k", aws.ErrDestinationUnverifiable, denied)),
	}
	want := map[string]string{
		"iam":    aws.ErrIAMAccessDenied.Error(),
		"policy": "Bucket policy not readable",
		"dest":   "Can't check the destination",
	}
	for name, err := range cases {
		got := Line(err, "retry")
		if !strings.HasPrefix(got, "refresh stopped after 2 updated: ") || !strings.Contains(got, want[name]) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestLineKeepsWrapperTextAroundABareSentinel(t *testing.T) {
	got := Line(fmt.Errorf("listing users for alice: %w", aws.ErrIAMAccessDenied), "retry")
	if got != "listing users for alice: "+aws.ErrIAMAccessDenied.Error() {
		t.Fatalf("%q", got)
	}
}

// A quoted name that contains ": could not …: " is part of the context,
// not a restated operation.
func TestDropRestatedLeavesQuotedTextAlone(t *testing.T) {
	err := fmt.Errorf("copy of %q stopped: %w", "a: could not b: c", sdkErr("S3", "PutObject", 403, "AccessDenied", "denied"))
	if got := Line(err, "retry"); !strings.Contains(got, `"a: could not b: c"`) {
		t.Fatalf("%q", got)
	}
	if got := dropRestated(`could not list buckets: could not read "x": `); got != "" {
		t.Fatalf("leading clauses kept: %q", got)
	}
}

// The real S3 error text carries a host ID; scrub removes it with the request ID.
func TestScrubRemovesTheS3HostID(t *testing.T) {
	raw := awstest.Denied("S3", "GetObject", "s3:GetObject").Error()
	if !strings.Contains(raw, awstest.HostID) {
		t.Fatalf("fixture lacks the host ID: %s", raw)
	}
	if got := scrub(raw); strings.Contains(got, "HostID") || strings.Contains(got, awstest.HostID) || strings.Contains(got, awstest.RequestID) {
		t.Fatalf("scrub kept an identifier: %q", got)
	}
}

func TestLineDropsControlCharacters(t *testing.T) {
	err := errors.New("open \x1b[31mreport\x1b]0;title\a.pdf\x9b2J\x7f:\tno such\nfile")
	for name, got := range map[string]string{"Line": Line(err, "retry"), "Message": Message(err, "press r")} {
		for _, r := range got {
			if unicode.IsControl(r) {
				t.Fatalf("%s kept control character %U: %q", name, r, got)
			}
		}
		if !strings.Contains(got, "no such file") {
			t.Fatalf("%s lost the readable text: %q", name, got)
		}
	}
}

// A denial names the operation even when its IAM action is long, so a
// notice titled "Not permitted" does not open with "Not permitted" again.
func TestDeniedMessageKeepsTheOperationWithALongAction(t *testing.T) {
	err := awstest.Denied("CloudWatch", "GetMetricStatistics", "cloudwatch:GetMetricStatistics")
	got := Message(err, "retry")
	if !strings.HasPrefix(got, "Read bucket statistics not permitted") || !strings.Contains(got, "cloudwatch:GetMetricStatistics") {
		t.Fatalf("Message = %q", got)
	}
	if n := len([]rune(got)); n > maxMessageCols {
		t.Fatalf("Message is %d columns, over %d: %q", n, maxMessageCols, got)
	}
}

// A 12-digit timestamp inside a name is not an account ID.
func TestTimestampsInNamesSurvive(t *testing.T) {
	local := fmt.Errorf("open %q: %w", "backup-202612031030.tar", os.ErrNotExist)
	if got := Line(local, "retry"); !strings.Contains(got, "backup-202612031030.tar") {
		t.Fatalf("Line mangled a local file name: %q", got)
	}
	wrapped := fmt.Errorf("upload of %q stopped: %w", "report_202612031200.csv", denied("S3", "PutObject"))
	if got := Line(wrapped, "retry"); !strings.Contains(got, "report_202612031200.csv") {
		t.Fatalf("Line mangled s3m's wrapper text: %q", got)
	}
	aws := &smithy.OperationError{ServiceID: "S3", OperationName: "CopyObject",
		Err: &smithy.GenericAPIError{Code: "InvalidRequest", Message: "Key logs/backup-202612031030.tar is too large"}}
	if got := Message(aws, "retry"); !strings.Contains(got, "backup-202612031030.tar") {
		t.Fatalf("Message mangled a key name: %q", got)
	}
}

// Account IDs that stand alone are still removed, in AWS text and in
// local text alike.
func TestStandaloneAccountIDsAreStillRemoved(t *testing.T) {
	for _, err := range []error{
		errors.New("not allowed for account 123456789012."),
		fmt.Errorf("bucket owned by 123456789012: %w", denied("S3", "PutObject")),
		&smithy.OperationError{ServiceID: "S3", OperationName: "GetObject",
			Err: &smithy.GenericAPIError{Code: "AccessDenied", Message: "account 123456789012 (owner) denied"}},
		errors.New(`bucket "123456789012" denied`),
		errors.New("accounts/123456789012/keys"),
	} {
		if got := Line(err, "retry"); strings.Contains(got, "123456789012") {
			t.Errorf("Line showed an account ID: %q", got)
		}
		if got := Message(err, "retry"); strings.Contains(got, "123456789012") {
			t.Errorf("Message showed an account ID: %q", got)
		}
	}
}

// An account ID inside an AWS hostname is still an account ID, even though
// it is joined to the labels around it like a name.
func TestAccountIDsInAWSHostnamesAreRemoved(t *testing.T) {
	texts := map[string]string{
		"access point":            "dial tcp: lookup myap-123456789012.s3-accesspoint.us-east-1.amazonaws.com: no such host",
		"access point ap- prefix": "lookup ap-123456789012.s3-accesspoint.us-east-1.amazonaws.com failed",
		"dualstack access point":  "lookup myap-123456789012.s3-accesspoint.dualstack.us-east-1.amazonaws.com failed",
		"s3 control":              "lookup 123456789012.s3-control.us-east-1.amazonaws.com: i/o timeout",
		"s3 control fips":         "lookup 123456789012.s3-control-fips.dualstack.us-east-1.amazonaws.com failed",
		"multi-region ap":         "lookup mfzwi23gnjvgw.mrap.accesspoint.s3-global.amazonaws.com via 123456789012.s3-control.amazonaws.com failed",
		"china partition":         "lookup myap-123456789012.s3-accesspoint.cn-north-1.amazonaws.com.cn failed",
		"api.aws host":            "lookup myap-123456789012.s3-accesspoint.dualstack.us-east-1.api.aws failed",
		"on.aws host":             "lookup 123456789012.example.on.aws failed",
		"upper case host":         "lookup MyAP-123456789012.S3-AccessPoint.US-East-1.AmazonAWS.com failed",
		"host ends a sentence":    "could not reach 123456789012.s3-control.us-east-1.amazonaws.com.",
		"host with port":          "dial tcp 123456789012.s3-control.us-east-1.amazonaws.com:443: connection refused",
		"https url":               `Get "https://myap-123456789012.s3-accesspoint.us-east-1.amazonaws.com/backup-202612031030.tar": EOF`,
		"url with query":          "Put https://123456789012.s3-control.us-east-1.amazonaws.com/v20180820/jobs?x=1: timeout",
		"account dot":             "denied for account.123456789012 by policy",
		"account dot at end":      "denied for account.123456789012",
		"Account dash":            "owner Account-123456789012 denied",
	}
	for name, text := range texts {
		errs := map[string]error{
			"local": errors.New(text),
			"aws": &smithy.OperationError{ServiceID: "S3", OperationName: "GetObject",
				Err: &smithy.GenericAPIError{Code: "InvalidRequest", Message: text}},
		}
		for kind, err := range errs {
			if got := LineWide(err, "retry"); strings.Contains(got, "123456789012") {
				t.Errorf("%s/%s: LineWide showed an account ID: %q", name, kind, got)
			}
			if got := Line(err, "retry"); strings.Contains(got, "123456789012") {
				t.Errorf("%s/%s: Line showed an account ID: %q", name, kind, got)
			}
			if kind == "aws" {
				if got := Message(err, "retry"); strings.Contains(got, "123456789012") {
					t.Errorf("%s/%s: Message showed an account ID: %q", name, kind, got)
				}
			}
		}
	}
}

// The hostname rule does not reach names that are not AWS hosts, nor the
// path after an AWS host.
func TestNamesNearAWSHostnamesSurvive(t *testing.T) {
	for name, tc := range map[string]struct{ text, keep string }{
		"key in a url path":   {`Get "https://example-bucket.s3.us-east-1.amazonaws.com/backup-202612031030.tar": EOF`, "backup-202612031030.tar"},
		"key after a host":    {"example-bucket.s3.amazonaws.com: report-202612031200.csv is too large", "report-202612031200.csv"},
		"other host":          {"lookup backup-202612031030.example.com failed", "backup-202612031030.example.com"},
		"look-alike suffix":   {"lookup build-202612031030.notamazonaws.com failed", "build-202612031030.notamazonaws.com"},
		"bucket name":         {"bucket logs-123456789012 is not empty", "logs-123456789012"},
		"file name":           {"open backup-202612031030.tar: no such file", "backup-202612031030.tar"},
		"accounts in a word":  {"open accountsbackup-202612031030.tar failed", "accountsbackup-202612031030.tar"},
		"bucket after a host": {"s3.amazonaws.com says logs-123456789012 is not empty", "logs-123456789012"},
	} {
		local := errors.New(tc.text)
		aws := &smithy.OperationError{ServiceID: "S3", OperationName: "GetObject",
			Err: &smithy.GenericAPIError{Code: "InvalidRequest", Message: tc.text}}
		if got := LineWide(local, "retry"); !strings.Contains(got, tc.keep) {
			t.Errorf("%s: LineWide lost %q: %q", name, tc.keep, got)
		}
		if got := Line(local, "retry"); !strings.Contains(got, tc.keep) {
			t.Errorf("%s: Line lost %q: %q", name, tc.keep, got)
		}
		if got := LineWide(aws, "retry"); !strings.Contains(got, tc.keep) {
			t.Errorf("%s: LineWide (aws) lost %q: %q", name, tc.keep, got)
		}
		if got := Message(aws, "retry"); !strings.Contains(got, tc.keep) && !strings.HasSuffix(got, "...") {
			t.Errorf("%s: Message lost %q: %q", name, tc.keep, got)
		}
	}
}

// A request or host ID ends at a comma or at the end of its line; the lines
// after it are kept.
func TestScrubIDsStopsAtTheEndOfALine(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"host id ends a line":    {"HostID: abc\nnext line", "\nnext line"},
		"request id ends a line": {"denied, RequestID: ABC\r\nnext line", "denied, \r\nnext line"},
		"both, then a comma":     {"RequestID: ABC, HostID: xyz=\nnext line", "\nnext line"},
		"id ends the text":       {"denied, HostID: xyz=", "denied, "},
	} {
		if got := ScrubIDs(tc.in); got != tc.want {
			t.Errorf("%s: ScrubIDs(%q) = %q, want %q", name, tc.in, got, tc.want)
		}
	}
	err := errors.New("upload failed, HostID: abc\nretry the next part")
	if got := Line(err, "retry"); got != "upload failed, retry the next part" {
		t.Errorf("Line lost the line after a host ID: %q", got)
	}
}
