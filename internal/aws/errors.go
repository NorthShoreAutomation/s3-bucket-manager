package aws

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// Kind is the broad category of an AWS failure.
type Kind int

const (
	// KindOther is any failure that is not one of the categories below.
	KindOther Kind = iota
	// KindDenied means the credentials are not permitted to perform the action.
	KindDenied
	// KindCredentials means the credentials are invalid, expired or mis-signed.
	KindCredentials
	// KindWrongRegion means the bucket lives in a different region.
	KindWrongRegion
	// KindThrottled means AWS is rate-limiting requests.
	KindThrottled
	// KindPrecondition means a conditional request did not hold.
	KindPrecondition
)

// String returns a short lowercase name for the kind.
func (k Kind) String() string {
	switch k {
	case KindDenied:
		return "denied"
	case KindCredentials:
		return "credentials"
	case KindWrongRegion:
		return "wrong region"
	case KindThrottled:
		return "throttled"
	case KindPrecondition:
		return "precondition"
	default:
		return "other"
	}
}

// Failure is a classified AWS error. It wraps the original error, so its
// Error text is unchanged and errors.Is / errors.As still reach the cause.
type Failure struct {
	Kind     Kind
	Service  string     // SDK service ID, e.g. "S3", "IAM"
	Op       string     // SDK operation name, e.g. "HeadObject"
	Action   string     // IAM action, e.g. "s3:GetObject"; empty if unknown
	Resource string     // resource named by the error (ARN or object key); may be empty
	Reason   DenyReason // why a denial happened, when AWS said; ReasonNone otherwise
	Code     string     // AWS error code; empty when the response had none
	Err      error
}

// Error returns the wrapped error's text.
func (f *Failure) Error() string {
	if f.Err == nil {
		return f.Kind.String() + " failure"
	}
	return f.Err.Error()
}

// Unwrap returns the wrapped error.
func (f *Failure) Unwrap() error { return f.Err }

var (
	deniedCodes     = codeSet("AccessDenied", "AccessDeniedException", "Forbidden")
	credentialCodes = codeSet("InvalidAccessKeyId", "SignatureDoesNotMatch", "ExpiredToken",
		"ExpiredTokenException", "InvalidClientTokenId", "RequestTimeTooSkewed")
	regionCodes   = codeSet("PermanentRedirect", "MovedPermanently")
	throttleCodes = codeSet("SlowDown", "Throttling", "ThrottlingException",
		"TooManyRequestsException", "RequestLimitExceeded")
	preconditionCodes = codeSet("PreconditionFailed", "ConditionalRequestConflict")
)

func codeSet(codes ...string) map[string]bool {
	m := make(map[string]bool, len(codes))
	for _, c := range codes {
		m[c] = true
	}
	return m
}

// Explain classifies err. It returns nil for nil and never nil otherwise.
// If err already wraps a *Failure, that Failure is returned unchanged.
func Explain(err error) *Failure {
	if err == nil {
		return nil
	}
	var existing *Failure
	if errors.As(err, &existing) {
		return existing
	}

	f := &Failure{Err: err}
	var opErr *smithy.OperationError
	if errors.As(err, &opErr) {
		f.Service = opErr.ServiceID
		f.Op = opErr.OperationName
	}
	var message string
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		f.Code = apiErr.ErrorCode()
		message = apiErr.ErrorMessage()
	}
	f.Kind = classify(f.Code, httpStatus(err))
	fillFromMessage(f, message)
	return f
}

// FailureFromS3Error classifies one per-key error from a DeleteObjects
// response. Resource is set to the object key.
func FailureFromS3Error(op string, e s3types.Error) *Failure {
	code := deref(e.Code)
	message := deref(e.Message)
	f := &Failure{
		Kind:    classify(code, 0),
		Service: "S3",
		Op:      op,
		Code:    code,
		Err:     &smithy.GenericAPIError{Code: code, Message: message, Fault: smithy.FaultClient},
	}
	fillFromMessage(f, message)
	f.Resource = deref(e.Key) // the key, not any ARN in the message
	return f
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func classify(code string, status int) Kind {
	switch {
	case deniedCodes[code]:
		return KindDenied
	case credentialCodes[code]:
		return KindCredentials
	case regionCodes[code]:
		return KindWrongRegion
	case throttleCodes[code]:
		return KindThrottled
	case preconditionCodes[code]:
		return KindPrecondition
	case code != "":
		return KindOther
	}
	switch status {
	case http.StatusForbidden:
		return KindDenied
	case http.StatusMovedPermanently:
		return KindWrongRegion
	case http.StatusTooManyRequests:
		return KindThrottled
	case http.StatusPreconditionFailed:
		return KindPrecondition
	}
	return KindOther
}

// httpStatus returns the HTTP status of the response behind err, or 0.
// awshttp.ResponseError and the S3 variant forward errors.As to the
// embedded smithyhttp.ResponseError.
func httpStatus(err error) int {
	if re := responseError(err); re != nil {
		return re.Response.StatusCode
	}
	return 0
}

func responseError(err error) *smithyhttp.ResponseError {
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) && re != nil && re.Response != nil && re.Response.Response != nil {
		return re
	}
	return nil
}

var (
	actionPattern   = regexp.MustCompile(`is not authorized to perform: (\S+)`)
	resourcePattern = regexp.MustCompile(`on resource:? "?([^"\s]+)`)
	validAction     = regexp.MustCompile(`^[a-z0-9-]+:[A-Za-z0-9*]+$`)
)

const trailingPunct = `.,;:"'()`

func fillFromMessage(f *Failure, message string) {
	if m := actionPattern.FindStringSubmatch(message); m != nil {
		if a := strings.TrimRight(m[1], trailingPunct); validAction.MatchString(a) {
			f.Action = a
		}
	}
	if f.Action == "" {
		f.Action = opAction(f.Service, f.Op)
	}
	if m := resourcePattern.FindStringSubmatch(message); m != nil {
		f.Resource = strings.TrimRight(m[1], trailingPunct)
	}
	f.Reason = denialReason(message)
}

// DenyReason is why AWS denied a request, when its message says.
type DenyReason int

const (
	// ReasonNone means the message gave no reason.
	ReasonNone DenyReason = iota
	// ReasonExplicitDeny is a Deny statement in an identity or resource policy.
	ReasonExplicitDeny
	// ReasonSCP is an organisation service control policy.
	ReasonSCP
	// ReasonBoundary is the identity's permissions boundary.
	ReasonBoundary
	// ReasonBlockPublicAccess is the bucket's or account's Block Public Access.
	ReasonBlockPublicAccess
)

// String returns the reason as AWS words it, or "" for ReasonNone.
func (r DenyReason) String() string {
	switch r {
	case ReasonExplicitDeny:
		return "explicit deny"
	case ReasonSCP:
		return "service control policy"
	case ReasonBoundary:
		return "permissions boundary"
	case ReasonBlockPublicAccess:
		return "Block Public Access"
	}
	return ""
}

func denialReason(message string) DenyReason {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "blockpublicpolicy"), strings.Contains(lower, "block public access"):
		return ReasonBlockPublicAccess
	case strings.Contains(lower, "service control policy"):
		return ReasonSCP
	case strings.Contains(lower, "permissions boundary"):
		return ReasonBoundary
	case strings.Contains(lower, "explicit deny"):
		return ReasonExplicitDeny
	}
	return ReasonNone
}

// opInfo is the IAM action an SDK operation needs and a short verb phrase
// for it, such as "List buckets".
type opInfo struct{ action, verb string }

// ops describes the SDK operations s3m uses.
var ops = map[string]opInfo{
	// S3 reads
	"ListBuckets":          {"s3:ListAllMyBuckets", "List buckets"},
	"HeadBucket":           {"s3:ListBucket", "Open bucket"},
	"GetBucketLocation":    {"s3:GetBucketLocation", "Read bucket region"},
	"ListObjects":          {"s3:ListBucket", "List files"},
	"ListObjectsV2":        {"s3:ListBucket", "List files"},
	"ListObjectVersions":   {"s3:ListBucketVersions", "List versions"},
	"HeadObject":           {"s3:GetObject", "Check file"},
	"GetObject":            {"s3:GetObject", "Download"},
	"GetBucketPolicy":      {"s3:GetBucketPolicy", "Read bucket policy"},
	"GetPublicAccessBlock": {"s3:GetBucketPublicAccessBlock", "Read public settings"},
	// S3 writes
	"PutObject":               {"s3:PutObject", "Upload"},
	"CreateMultipartUpload":   {"s3:PutObject", "Upload"},
	"UploadPart":              {"s3:PutObject", "Upload"},
	"CompleteMultipartUpload": {"s3:PutObject", "Upload"},
	"AbortMultipartUpload":    {"s3:AbortMultipartUpload", "Cancel upload"},
	"DeleteObject":            {"s3:DeleteObject", "Delete"},
	"DeleteObjects":           {"s3:DeleteObject", "Delete"},
	"CreateBucket":            {"s3:CreateBucket", "Create bucket"},
	"DeleteBucket":            {"s3:DeleteBucket", "Delete bucket"},
	"PutBucketPolicy":         {"s3:PutBucketPolicy", "Change bucket policy"},
	"DeleteBucketPolicy":      {"s3:DeleteBucketPolicy", "Remove bucket policy"},
	"PutPublicAccessBlock":    {"s3:PutBucketPublicAccessBlock", "Change public settings"},
	// IAM
	"ListUsers":        {"iam:ListUsers", "List users"},
	"ListUserTags":     {"iam:ListUserTags", "Read user tags"},
	"TagUser":          {"iam:TagUser", "Tag user"},
	"CreateUser":       {"iam:CreateUser", "Create user"},
	"DeleteUser":       {"iam:DeleteUser", "Delete user"},
	"GetUserPolicy":    {"iam:GetUserPolicy", "Read user access"},
	"PutUserPolicy":    {"iam:PutUserPolicy", "Grant user access"},
	"DeleteUserPolicy": {"iam:DeleteUserPolicy", "Remove user access"},
	"ListUserPolicies": {"iam:ListUserPolicies", "List user policies"},
	"ListAccessKeys":   {"iam:ListAccessKeys", "List access keys"},
	"CreateAccessKey":  {"iam:CreateAccessKey", "Create access key"},
	"DeleteAccessKey":  {"iam:DeleteAccessKey", "Delete access key"},
	"UpdateAccessKey":  {"iam:UpdateAccessKey", "Change access key"},
	// CloudWatch and STS
	"GetMetricStatistics": {"cloudwatch:GetMetricStatistics", "Read bucket statistics"},
	"GetCallerIdentity":   {"sts:GetCallerIdentity", "Check identity"},
}

func opAction(service, op string) string {
	if info, ok := ops[op]; ok {
		return info.action
	}
	if service == "IAM" && op != "" {
		return "iam:" + op
	}
	return ""
}

// OpVerb is a short verb phrase for an SDK operation, such as "List buckets"
// for ListBuckets, or "" when the operation is unknown.
func OpVerb(op string) string { return ops[op].verb }

const maxMessageCols = 76

// Message returns one plain line describing err, suitable for a status bar.
// It never includes request IDs, host IDs, ARNs or account IDs.
func Message(err error) string {
	f := Explain(err)
	if f == nil {
		return ""
	}
	switch f.Kind {
	case KindDenied:
		return deniedMessage(f)
	case KindCredentials:
		return "AWS credentials are invalid or expired. Renew them and press r."
	case KindWrongRegion:
		// No CLI flags: the TUI shows this, and s3m already retries in the
		// bucket's region where it can. The CLI adds its own hint.
		if region := WrongRegion(err); region != "" {
			return "This bucket is in " + region + "."
		}
		return "This bucket is in another region."
	case KindThrottled:
		return "AWS is throttling requests. Wait and press r."
	case KindPrecondition:
		return "The object changed during the upload check. Review and retry."
	}
	return otherMessage(f)
}

func deniedMessage(f *Failure) string {
	verb := OpVerb(f.Op)
	if verb == "" {
		verb = "Action"
	}
	if f.Reason == ReasonBlockPublicAccess {
		return fit(verb+" not permitted: Block Public Access prevents it.",
			"Not permitted: Block Public Access prevents it.")
	}
	if f.Action == "" {
		return verb + " not permitted with these credentials."
	}
	return fit(
		verb+" not permitted: these credentials lack "+f.Action+".",
		verb+" not permitted: credentials lack "+f.Action+".",
		"Not permitted: these credentials lack "+f.Action+".",
		"Not permitted: missing "+f.Action+".",
	)
}

// fit returns the first candidate within the column limit, else the last
// candidate truncated.
func fit(candidates ...string) string {
	for _, c := range candidates {
		if len([]rune(c)) <= maxMessageCols {
			return c
		}
	}
	return truncate(candidates[len(candidates)-1])
}

// WrongRegion is the bucket's region from a wrong-region error's
// X-Amz-Bucket-Region header, or "" when err is not one or the header is
// missing or malformed.
func WrongRegion(err error) string {
	f := Explain(err)
	if f == nil || f.Kind != KindWrongRegion {
		return ""
	}
	return bucketRegion(f)
}

func bucketRegion(f *Failure) string {
	re := responseError(f.Err)
	if re == nil {
		return ""
	}
	region := re.Response.Header.Get("X-Amz-Bucket-Region")
	if !regionPattern.MatchString(region) {
		return ""
	}
	return region
}

var regionPattern = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

func otherMessage(f *Failure) string {
	var msg string
	var apiErr smithy.APIError
	if errors.As(f.Err, &apiErr) {
		msg = apiErr.ErrorMessage()
		if msg == "" {
			msg = apiErr.ErrorCode()
		}
	}
	if msg != "" {
		if verb := OpVerb(f.Op); verb != "" {
			msg = verb + " failed: " + msg
		}
	} else if f.Err != nil {
		msg = f.Err.Error()
	}
	msg = sanitize(msg)
	if msg == "" {
		msg = "AWS request failed."
	}
	return truncate(msg)
}

var noisePatterns = []*regexp.Regexp{
	regexp.MustCompile(`operation error [^:,]+: [^,]+, `),
	regexp.MustCompile(`https? response error StatusCode: \d+, `),
	regexp.MustCompile(`RequestID: [^,]*,? ?`),
	regexp.MustCompile(`HostID: [^,]*,? ?`),
	regexp.MustCompile(`api error [^:]*: `),
}

var (
	arnPattern     = regexp.MustCompile(`"?arn:aws[a-zA-Z-]*:\S*`)
	accountPattern = regexp.MustCompile(`\b\d{12}\b`)
	spacePattern   = regexp.MustCompile(`\s+`)
)

// sanitize removes SDK noise and identifiers and collapses the text to one line.
func sanitize(s string) string {
	for _, p := range noisePatterns {
		s = p.ReplaceAllString(s, "")
	}
	s = arnPattern.ReplaceAllString(s, "<resource>")
	s = accountPattern.ReplaceAllString(s, "<account>")
	s = spacePattern.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// truncate shortens s to the column limit, preferring a word boundary.
func truncate(s string) string {
	r := []rune(s)
	if len(r) <= maxMessageCols {
		return s
	}
	cut := string(r[:maxMessageCols-3])
	if i := strings.LastIndex(cut, " "); i > maxMessageCols/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:") + "..."
}
