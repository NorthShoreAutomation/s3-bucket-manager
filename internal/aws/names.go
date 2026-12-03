package aws

import (
	"net"
	"regexp"
	"strings"
)

var (
	bucketNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*[a-z0-9]$`)
	regionNamePattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
	partitionPattern  = regexp.MustCompile(`^aws(-[a-z]+)*$`)
)

// ValidBucketName reports whether name follows the S3 general purpose bucket
// naming rules. It rejects wildcards and patterns, so a name that passes can be
// placed in an ARN without widening it.
func ValidBucketName(name string) bool {
	if len(name) < 3 || len(name) > 63 || !bucketNamePattern.MatchString(name) ||
		strings.Contains(name, "..") || net.ParseIP(name) != nil {
		return false
	}
	for _, prefix := range []string{"xn--", "sthree-", "amzn-s3-demo-"} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	for _, suffix := range []string{"-s3alias", "--ol-s3", ".mrap", "--x-s3", "--table-s3"} {
		if strings.HasSuffix(name, suffix) {
			return false
		}
	}
	return true
}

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
