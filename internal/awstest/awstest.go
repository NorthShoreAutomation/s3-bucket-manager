// Package awstest builds errors shaped like the ones the AWS SDK returns,
// and a fake credential_process helper, for tests in any package. It
// imports only the SDK's transport and smithy packages and the standard
// library, never internal/aws, so internal/aws's own tests can use it.
package awstest

import (
	"errors"
	"fmt"
	"net/http"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// Opt adjusts an error built by Err.
type Opt func(*spec)

type spec struct {
	requestID string
	hostID    string
	header    http.Header
}

// WithRequestID sets the request ID the SDK reports for the failed call.
func WithRequestID(id string) Opt { return func(s *spec) { s.requestID = id } }

// WithHostID wraps the response error the way S3's SDK client does, so the
// error carries a host ID (S3's x-amz-id-2) and prints it.
func WithHostID(id string) Opt { return func(s *spec) { s.hostID = id } }

// WithRegionHeader sets the X-Amz-Bucket-Region response header S3 sends
// when a bucket lives in another region.
func WithRegionHeader(region string) Opt {
	return func(s *spec) { s.header.Set("X-Amz-Bucket-Region", region) }
}

// Err is the nested error the SDK returns for a failed HTTP call:
// OperationError -> awshttp.ResponseError -> smithyhttp.ResponseError -> API
// error. With an empty code and message the response has no body and no API
// error, as for a failed HEAD.
func Err(service, op string, status int, code, msg string, opts ...Opt) error {
	s := spec{header: http.Header{}}
	for _, opt := range opts {
		opt(&s)
	}
	var inner error = &smithy.GenericAPIError{Code: code, Message: msg}
	if code == "" && msg == "" {
		inner = errors.New("http response body was empty")
	}
	var resp error = &awshttp.ResponseError{
		RequestID: s.requestID,
		ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status, Header: s.header}},
			Err:      inner,
		},
	}
	if s.hostID != "" {
		resp = &S3ResponseError{ResponseError: resp.(*awshttp.ResponseError), HostID: s.hostID}
	}
	return &smithy.OperationError{ServiceID: service, OperationName: op, Err: resp}
}

// S3ResponseError copies the shape of the SDK's s3shared.ResponseError,
// which lives in an internal package: the HTTP response error plus S3's
// host ID, printed the way the SDK prints it.
type S3ResponseError struct {
	*awshttp.ResponseError
	HostID string
}

// ServiceHostID returns the host ID, as the SDK's type does.
func (e *S3ResponseError) ServiceHostID() string { return e.HostID }

// Error matches the SDK's format.
func (e *S3ResponseError) Error() string {
	return fmt.Sprintf("https response error StatusCode: %d, RequestID: %s, HostID: %s, %v",
		e.Response.StatusCode, e.RequestID, e.HostID, e.Err)
}

// As forwards to the embedded response error, as the SDK's type does.
func (e *S3ResponseError) As(target any) bool { return errors.As(e.ResponseError, target) }

// APIErr is the flat shape, an API error inside an OperationError with no
// HTTP layer.
func APIErr(service, op, code, msg string) error {
	return &smithy.OperationError{ServiceID: service, OperationName: op, Err: &smithy.GenericAPIError{Code: code, Message: msg}}
}

// RequestID is the fake request ID Denied carries.
const RequestID = "REQ1234567890ABCD"

// HostID is the fake S3 host ID Denied carries for S3.
const HostID = "Zm9vYmFyHostIDvalue="

// Denied is a 403 AccessDenied shaped like a real one: its text carries a
// request ID, ARNs and an account number, and for S3 a host ID, all of
// which must stay off the screen.
func Denied(service, op, action string) error {
	msg := fmt.Sprintf("User: arn:aws:iam::123456789012:user/restricted is not authorized to perform: %s on resource: \"arn:aws:s3:::example-bucket\" because no identity-based policy allows the %s action", action, action)
	opts := []Opt{WithRequestID(RequestID)}
	if service == "S3" {
		opts = append(opts, WithHostID(HostID))
	}
	return Err(service, op, http.StatusForbidden, "AccessDenied", msg, opts...)
}
