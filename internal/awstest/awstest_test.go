package awstest

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
)

func TestDeniedIsRealistic(t *testing.T) {
	raw := Denied("S3", "ListObjectsV2", "s3:ListBucket").Error()
	for _, want := range []string{"RequestID", "HostID", "arn:aws", "123456789012", "StatusCode: 403", "AccessDenied"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("Denied lacks %q: %s", want, raw)
		}
	}
}

func TestErrCarriesStatusCodeAndOptions(t *testing.T) {
	err := Err("S3", "HeadObject", 301, "", "", WithRegionHeader("eu-west-1"), WithRequestID("REQ"))
	var resp *awshttp.ResponseError
	if !errors.As(err, &resp) {
		t.Fatalf("no response error: %v", err)
	}
	if resp.HTTPStatusCode() != http.StatusMovedPermanently || resp.RequestID != "REQ" || resp.Response.Header.Get("X-Amz-Bucket-Region") != "eu-west-1" {
		t.Fatalf("status %d, request %q, header %v", resp.HTTPStatusCode(), resp.RequestID, resp.Response.Header)
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		t.Fatalf("a body-less response has no API error: %v", api)
	}
	if !errors.As(Err("S3", "PutObject", 412, "PreconditionFailed", "no"), &api) || api.ErrorCode() != "PreconditionFailed" {
		t.Fatal("the API error code is lost")
	}
}

func TestAPIErrHasNoHTTPLayer(t *testing.T) {
	err := APIErr("S3", "ListObjectsV2", "ExpiredToken", "expired")
	var resp *awshttp.ResponseError
	var op *smithy.OperationError
	if errors.As(err, &resp) || !errors.As(err, &op) || op.Service() != "S3" {
		t.Fatalf("flat shape: %#v", err)
	}
}
