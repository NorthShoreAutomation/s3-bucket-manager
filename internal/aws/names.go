package aws

import (
	"errors"
	"net"
	"regexp"
	"strings"
	"unicode"
)

var (
	bucketNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*[a-z0-9]$`)
	regionNamePattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
	partitionPattern  = regexp.MustCompile(`^aws(-[a-z]+)*$`)
)

// ValidateBucketName checks name against the S3 general purpose bucket
// naming rules and says which rule it breaks. It rejects wildcards and
// patterns, so a name that passes can be placed in an ARN without widening it.
func ValidateBucketName(name string) error {
	if len(name) < 3 || len(name) > 63 || !bucketNamePattern.MatchString(name) ||
		strings.Contains(name, "..") || net.ParseIP(name) != nil {
		return errors.New("use 3-63 lowercase letters, numbers, dots, or hyphens; start and end with a letter or number")
	}
	for _, prefix := range []string{"xn--", "sthree-", "amzn-s3-demo-"} {
		if strings.HasPrefix(name, prefix) {
			return errors.New("bucket name uses a reserved prefix")
		}
	}
	for _, suffix := range []string{"-s3alias", "--ol-s3", ".mrap", "--x-s3", "--table-s3"} {
		if strings.HasSuffix(name, suffix) {
			return errors.New("bucket name uses a reserved suffix")
		}
	}
	return nil
}

// ValidateExistingBucketName checks only that name can refer to an existing
// bucket: it is not empty and has no slash, wildcard, whitespace or control
// character. Use it for buckets s3m does not create, which may predate the
// current naming rules (uppercase, underscores, reserved prefixes).
// ValidateBucketName is for names s3m creates.
func ValidateExistingBucketName(name string) error {
	if name == "" {
		return errors.New("bucket name is empty")
	}
	for _, r := range name {
		if r == '/' || r == '*' || r == '?' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("bucket name has a slash, wildcard, space or control character")
		}
	}
	return nil
}

// ValidBucketName reports whether ValidateBucketName accepts name.
func ValidBucketName(name string) bool { return ValidateBucketName(name) == nil }

// ValidRegion reports whether region looks like an AWS region name, such as
// us-east-1 or us-gov-west-1.
func ValidRegion(region string) bool {
	return len(region) <= 32 && regionNamePattern.MatchString(region)
}

// defaultPartition is used when the caller's partition is unknown.
const defaultPartition = "aws"

// partitionFromARN returns the partition of arn (aws, aws-us-gov, aws-cn, ...),
// or "aws" when arn is not a parsable ARN.
func partitionFromARN(arn string) string {
	parts := strings.SplitN(arn, ":", 3)
	if len(parts) < 3 || parts[0] != "arn" || !partitionPattern.MatchString(parts[1]) {
		return defaultPartition
	}
	return parts[1]
}

// partition is the AWS partition of the caller's credentials, used to build
// S3 and IAM ARNs.
func (c *Client) partition() string {
	return partitionFromARN(c.CallerARN)
}
