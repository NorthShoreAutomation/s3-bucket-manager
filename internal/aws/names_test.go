package aws

import (
	"strings"
	"testing"
)

func TestValidateBucketNameGivesTheReason(t *testing.T) {
	cases := map[string]string{
		"example-bucket":        "",
		"demo.media-archive":    "",
		"ab":                    "3-63 lowercase",
		strings.Repeat("a", 64): "3-63 lowercase",
		"Example":               "3-63 lowercase",
		"under_score":           "3-63 lowercase",
		"a..b":                  "3-63 lowercase",
		"192.168.1.1":           "3-63 lowercase",
		"-leading":              "3-63 lowercase",
		"prod-*":                "3-63 lowercase",
		"arn:aws:s3:::x":        "3-63 lowercase",
		"bad\x1bname":           "3-63 lowercase",
		"xn--bucket":            "reserved prefix",
		"sthree-bucket":         "reserved prefix",
		"amzn-s3-demo-bucket":   "reserved prefix",
		"bucket-s3alias":        "reserved suffix",
		"bucket--ol-s3":         "reserved suffix",
		"bucket.mrap":           "reserved suffix",
		"bucket--x-s3":          "reserved suffix",
		"bucket--table-s3":      "reserved suffix",
	}
	for name, want := range cases {
		err := ValidateBucketName(name)
		if want == "" {
			if err != nil || !ValidBucketName(name) {
				t.Errorf("%q rejected: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) || ValidBucketName(name) {
			t.Errorf("%q: got %v, want a %q reason", name, err, want)
		}
	}
}

func TestValidRegion(t *testing.T) {
	for _, r := range []string{"us-east-1", "eu-west-2", "us-gov-west-1"} {
		if !ValidRegion(r) {
			t.Errorf("%q rejected", r)
		}
	}
	for _, r := range []string{"", "us east 1", "eu-west", "US-EAST-1", strings.Repeat("a-", 20) + "1"} {
		if ValidRegion(r) {
			t.Errorf("%q accepted", r)
		}
	}
}

func TestValidateExistingBucketName(t *testing.T) {
	// The legacy http-copy charset: letters, digits, '.', '_' and '-', up to
	// 255 characters.
	for _, name := range []string{"example-bucket", "Legacy_Bucket", "xn--example-bucket", "logs.example.com", strings.Repeat("a", 255)} {
		if err := ValidateExistingBucketName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", "a/b", "a*", "a?", "a b", "a\tb", "a\x1bb", "a b",
		"a#b", "a%20b", "a:b", "a@b", `a"b`, "a'b", "bücket", strings.Repeat("a", 256)} {
		if ValidateExistingBucketName(name) == nil {
			t.Errorf("%q accepted", name)
		}
	}
}
