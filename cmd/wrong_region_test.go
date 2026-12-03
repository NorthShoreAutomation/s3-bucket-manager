package cmd

import (
	"errors"
	"net/http"
	"testing"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

func wrongRegionErr(region string) error {
	h := http.Header{}
	if region != "" {
		h.Set("X-Amz-Bucket-Region", region)
	}
	return &smithy.OperationError{ServiceID: "S3", OperationName: "HeadObject", Err: &awshttp.ResponseError{
		ResponseError: &smithyhttp.ResponseError{Response: &smithyhttp.Response{Response: &http.Response{StatusCode: 301, Header: h}},
			Err: errors.New("http response body was empty")}}}
}

// The shared message has no CLI flags (the TUI uses it); the CLI adds them.
func TestWrongRegionKeepsCLIWording(t *testing.T) {
	if got, want := cliMessage(wrongRegionErr("eu-west-1")), "Bucket is in another region; reopen with --region eu-west-1."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := cliMessage(wrongRegionErr("")), "Bucket is in another region; reopen with the bucket's --region."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
