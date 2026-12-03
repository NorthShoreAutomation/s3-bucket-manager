package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/aws/smithy-go"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"

	"github.com/dcorbell/s3m/internal/model"
)

// ErrCustomisedPolicy means a user's s3m-bucket-access policy holds something
// s3m did not write, such as a Deny, a Condition or a foreign statement.
// s3m shows what it can parse but never rewrites such a policy, because
// rewriting would drop or invert what it does not understand.
var ErrCustomisedPolicy = errors.New("customised policy")

// CustomisedPolicyError reports why a policy is customised. It matches
// ErrCustomisedPolicy with errors.Is.
type CustomisedPolicyError struct {
	Username string
	Reasons  []string
}

func (e *CustomisedPolicyError) Error() string {
	who := "the " + policyName + " policy"
	if e.Username != "" {
		who = fmt.Sprintf("the %s policy of user %q", policyName, e.Username)
	}
	reasons := e.Reasons
	more := ""
	if len(reasons) > 3 {
		more = fmt.Sprintf("; and %d more", len(reasons)-3)
		reasons = reasons[:3]
	}
	return fmt.Sprintf("%s was changed outside s3m (%s%s), so s3m will not modify it",
		who, strings.Join(reasons, "; "), more)
}

// Is reports whether target is ErrCustomisedPolicy.
func (e *CustomisedPolicyError) Is(target error) bool { return target == ErrCustomisedPolicy }

// actionsForPermission maps a permission level to the corresponding S3 IAM action strings.
func actionsForPermission(level model.PermissionLevel) []string {
	switch level {
	case model.PermRead:
		return []string{"s3:GetObject", "s3:ListBucket"}
	case model.PermReadWrite:
		return []string{
			"s3:GetObject",
			"s3:PutObject",
			"s3:ListBucket",
			"s3:AbortMultipartUpload",
			"s3:ListMultipartUploadParts",
			"s3:ListBucketMultipartUploads",
		}
	case model.PermReadWriteDelete:
		return []string{
			"s3:GetObject",
			"s3:PutObject",
			"s3:ListBucket",
			"s3:AbortMultipartUpload",
			"s3:ListMultipartUploadParts",
			"s3:ListBucketMultipartUploads",
			"s3:DeleteObject",
		}
	default:
		return []string{"s3:GetObject", "s3:ListBucket"}
	}
}

var permissionLevels = []model.PermissionLevel{model.PermRead, model.PermReadWrite, model.PermReadWriteDelete}

// LevelForAction returns the lowest s3m permission level that grants action,
// or false when no level does.
func LevelForAction(action string) (model.PermissionLevel, bool) {
	for _, level := range permissionLevels {
		if slices.Contains(actionsForPermission(level), action) {
			return level, true
		}
	}
	return "", false
}

// levelForActions returns the level whose action set equals actions exactly.
// Any other set, including a subset, a superset or a wildcard, is not s3m's.
func levelForActions(actions []string) (model.PermissionLevel, bool) {
	have := sortedUnique(actions)
	for _, level := range permissionLevels {
		if slices.Equal(have, sortedUnique(actionsForPermission(level))) {
			return level, true
		}
	}
	return "", false
}

func sortedUnique(values []string) []string {
	out := slices.Clone(values)
	sort.Strings(out)
	return slices.Compact(out)
}

// validateAccesses rejects bucket names that are not plain S3 bucket names
// (wildcards, patterns, ARNs) and unknown permission levels, before any
// request is sent.
func validateAccesses(accesses []model.BucketAccess) error {
	for _, a := range accesses {
		if !ValidBucketName(a.Bucket) {
			return fmt.Errorf("%q is not a valid bucket name; wildcards and patterns are not allowed", a.Bucket)
		}
		if !slices.Contains(permissionLevels, a.Permission) {
			return fmt.Errorf("unknown permission level %q for bucket %q", a.Permission, a.Bucket)
		}
	}
	return nil
}

// buildBucketPolicyWithPermissions builds an IAM policy document with one statement per bucket,
// each scoped to the permission level specified in the access list, plus the
// self-read statement. ARNs use partition (aws, aws-us-gov, aws-cn, ...).
func buildBucketPolicyWithPermissions(accesses []model.BucketAccess, partition string) map[string]interface{} {
	statements := make([]map[string]interface{}, 0, len(accesses)+1)
	for i, a := range accesses {
		statements = append(statements, map[string]interface{}{
			"Sid":    fmt.Sprintf("s3m%d", i),
			"Effect": "Allow",
			"Action": actionsForPermission(a.Permission),
			"Resource": []string{
				fmt.Sprintf("arn:%s:s3:::%s", partition, a.Bucket),
				fmt.Sprintf("arn:%s:s3:::%s/*", partition, a.Bucket),
			},
		})
	}
	statements = append(statements, selfReadStatement(partition))
	return map[string]interface{}{
		// ${aws:username} in the self-read statement requires this version.
		"Version":   "2012-10-17",
		"Statement": statements,
	}
}

// selfReadSid identifies the statement that lets a managed user read its own
// s3m policy, so s3m can show that user what its key may do.
const selfReadSid = "s3mSelfRead"

// selfReadStatement allows the calling user to read its own inline policies,
// and nothing else. iam:GetUserPolicy cannot be limited to one policy name, so
// the key can read every inline policy attached to itself. ${aws:username}
// resolves to the caller's user name.
func selfReadStatement(partition string) map[string]interface{} {
	return map[string]interface{}{
		"Sid":      selfReadSid,
		"Effect":   "Allow",
		"Action":   []string{"iam:GetUserPolicy"},
		"Resource": selfReadResource(partition),
	}
}

func selfReadResource(partition string) string {
	return fmt.Sprintf("arn:%s:iam::*:user/${aws:username}", partition)
}

// legacySelfReadActions is the wider self-read statement written before it
// was narrowed to iam:GetUserPolicy. It is still recognised as s3m's, so a
// refresh replaces it with the narrow one.
var legacySelfReadActions = []string{"iam:GetUser", "iam:GetUserPolicy", "iam:ListUserPolicies"}

// GetUserBucketAccess retrieves the bucket access list for a user by parsing their
// s3m-bucket-access inline policy. When the policy is customised it returns
// the buckets of the s3m statements it could parse together with a
// *CustomisedPolicyError; such a result is for display only.
func (c *Client) GetUserBucketAccess(ctx context.Context, username string) ([]model.BucketAccess, error) {
	accesses, _, err := c.readBucketAccess(ctx, username)
	return accesses, err
}

// readBucketAccess reads and parses a user's s3m policy. found is false when the
// user has no s3m policy (NoSuchEntity), which is not an error. A customised
// policy returns found=true, the parsed s3m buckets and a *CustomisedPolicyError.
func (c *Client) readBucketAccess(ctx context.Context, username string) (accesses []model.BucketAccess, found bool, err error) {
	output, err := c.IAM.GetUserPolicy(ctx, &iam.GetUserPolicyInput{
		UserName:   awssdk.String(username),
		PolicyName: awssdk.String(policyName),
	})
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchEntity" {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("could not get policy for user %q: %w", username, err)
	}
	if output == nil {
		return nil, false, errors.New("policy response was empty")
	}
	accesses, err = parseBucketAccess(awssdk.ToString(output.PolicyDocument), c.partition())
	var custom *CustomisedPolicyError
	if errors.As(err, &custom) {
		custom.Username = username
		return accesses, true, custom
	}
	if err != nil {
		return nil, false, err
	}
	return accesses, true, nil
}

var s3mSidPattern = regexp.MustCompile(`^s3m[0-9]+$`)

// parseBucketAccess maps a URL-encoded s3m policy document back to bucket
// access. It is strict: a statement counts as s3m's only if it is exactly what
// s3m writes for partition. Anything else makes the policy customised: the
// buckets of the s3m statements are returned with a *CustomisedPolicyError.
func parseBucketAccess(encoded, partition string) ([]model.BucketAccess, error) {
	docStr, err := url.QueryUnescape(encoded)
	if err != nil {
		return nil, fmt.Errorf("could not decode policy document: %w", err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(docStr), &doc); err != nil || doc == nil {
		return nil, fmt.Errorf("could not parse policy document: %w", errors.Join(err, errors.New("not a JSON object")))
	}

	var reasons []string
	for _, key := range sortedKeys(doc) {
		if key != "Version" && key != "Statement" {
			reasons = append(reasons, fmt.Sprintf("document has %s", key))
		}
	}
	if version, _ := jsonString(doc["Version"]); version != "2012-10-17" {
		reasons = append(reasons, "policy version is not 2012-10-17")
	}
	var statements []json.RawMessage
	if json.Unmarshal(doc["Statement"], &statements) != nil {
		reasons = append(reasons, "statements are not a list")
	}

	var accesses []model.BucketAccess
	index := map[string]int{}
	for i, raw := range statements {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			reasons = append(reasons, fmt.Sprintf("statement #%d is not an object", i+1))
			continue
		}
		sid, _ := jsonString(fields["Sid"])
		label := fmt.Sprintf("statement %q", sid)
		if sid == "" {
			label = fmt.Sprintf("statement #%d", i+1)
		}
		if sid == selfReadSid {
			if !isS3mSelfRead(fields, partition) {
				reasons = append(reasons, label+" is not the s3m self-read grant")
			}
			continue
		}
		access, reason := s3mBucketStatement(fields, partition)
		if reason != "" {
			reasons = append(reasons, label+" "+reason)
			continue
		}
		if at, seen := index[access.Bucket]; seen {
			if accesses[at].Permission != access.Permission {
				reasons = append(reasons, fmt.Sprintf("bucket %q has two levels", access.Bucket))
			}
			continue
		}
		index[access.Bucket] = len(accesses)
		accesses = append(accesses, access)
	}
	if len(reasons) > 0 {
		return accesses, &CustomisedPolicyError{Reasons: reasons}
	}
	return accesses, nil
}

// s3mBucketStatement returns the access of a statement exactly as s3m writes
// it, or the reason it is not one.
func s3mBucketStatement(fields map[string]json.RawMessage, partition string) (model.BucketAccess, string) {
	if extra := extraKeys(fields); extra != "" {
		return model.BucketAccess{}, "uses " + extra
	}
	if sid, _ := jsonString(fields["Sid"]); !s3mSidPattern.MatchString(sid) {
		return model.BucketAccess{}, "was not written by s3m"
	}
	if effect, _ := jsonString(fields["Effect"]); effect != "Allow" {
		return model.BucketAccess{}, "is not an Allow"
	}
	actions, ok := jsonStrings(fields["Action"])
	level, known := levelForActions(actions)
	if !ok || !known {
		return model.BucketAccess{}, "grants actions other than an s3m level"
	}
	resources, ok := jsonStrings(fields["Resource"])
	prefix := "arn:" + partition + ":s3:::"
	if !ok || len(resources) != 2 {
		return model.BucketAccess{}, "has resources s3m did not write"
	}
	bucket := ""
	for _, r := range resources {
		if !strings.HasSuffix(r, "/*") && strings.HasPrefix(r, prefix) {
			bucket = strings.TrimPrefix(r, prefix)
		}
	}
	if !ValidBucketName(bucket) || !slices.Equal(sortedUnique(resources), []string{prefix + bucket, prefix + bucket + "/*"}) {
		return model.BucketAccess{}, "has resources s3m did not write"
	}
	return model.BucketAccess{Bucket: bucket, Permission: level}, ""
}

// isS3mSelfRead reports whether fields is s3m's self-read statement, current
// or legacy. The legacy form always used the aws partition.
func isS3mSelfRead(fields map[string]json.RawMessage, partition string) bool {
	if extraKeys(fields) != "" {
		return false
	}
	if effect, _ := jsonString(fields["Effect"]); effect != "Allow" {
		return false
	}
	actions, ok := jsonStrings(fields["Action"])
	if !ok || (!slices.Equal(sortedUnique(actions), []string{"iam:GetUserPolicy"}) && !slices.Equal(sortedUnique(actions), legacySelfReadActions)) {
		return false
	}
	resources, ok := jsonStrings(fields["Resource"])
	return ok && len(resources) == 1 &&
		(resources[0] == selfReadResource(partition) || resources[0] == selfReadResource(defaultPartition))
}

// extraKeys names statement keys other than Sid, Effect, Action and Resource,
// such as Condition, NotAction, NotResource, Principal or NotPrincipal.
func extraKeys(fields map[string]json.RawMessage) string {
	var extra []string
	for _, key := range sortedKeys(fields) {
		switch key {
		case "Sid", "Effect", "Action", "Resource":
		default:
			extra = append(extra, key)
		}
	}
	return strings.Join(extra, ", ")
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func jsonString(raw json.RawMessage) (string, bool) {
	var s string
	if raw == nil || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// jsonStrings reads a policy value that is one string or a non-empty list of
// strings.
func jsonStrings(raw json.RawMessage) ([]string, bool) {
	if s, ok := jsonString(raw); ok {
		return []string{s}, true
	}
	var list []string
	if raw == nil || json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return nil, false
	}
	return list, true
}

// SetUserBucketAccess replaces a user's bucket access policy. If accesses is empty,
// the policy is deleted entirely. It refuses, with no change, a user that is
// not managed by s3m (ErrNotManagedUser), a policy that is customised
// (ErrCustomisedPolicy) or a policy that cannot be read.
func (c *Client) SetUserBucketAccess(ctx context.Context, username string, accesses []model.BucketAccess) error {
	if err := validateAccesses(accesses); err != nil {
		return err
	}
	if err := c.requireManaged(ctx, username); err != nil {
		return err
	}
	_, found, err := c.readBucketAccess(ctx, username)
	if err != nil {
		return err
	}
	if len(accesses) == 0 && !found {
		return nil
	}
	return c.writeBucketAccess(ctx, username, accesses)
}

// writeBucketAccess writes accesses without any check. Callers must have
// confirmed the user is managed and its current policy is not customised.
func (c *Client) writeBucketAccess(ctx context.Context, username string, accesses []model.BucketAccess) error {
	if len(accesses) == 0 {
		_, err := c.IAM.DeleteUserPolicy(ctx, &iam.DeleteUserPolicyInput{
			UserName:   awssdk.String(username),
			PolicyName: awssdk.String(policyName),
		})
		if err != nil {
			var apiErr smithy.APIError
			if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchEntity" {
				return nil
			}
			return fmt.Errorf("could not delete policy for user %q: %w", username, err)
		}
		return nil
	}

	policyJSON, err := json.Marshal(buildBucketPolicyWithPermissions(accesses, c.partition()))
	if err != nil {
		return fmt.Errorf("could not build policy: %w", err)
	}
	_, err = c.IAM.PutUserPolicy(ctx, &iam.PutUserPolicyInput{
		UserName:       awssdk.String(username),
		PolicyName:     awssdk.String(policyName),
		PolicyDocument: awssdk.String(string(policyJSON)),
	})
	if err != nil {
		return fmt.Errorf("could not set policy for user %q: %w", username, err)
	}
	return nil
}
