package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/aws/smithy-go"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/dcorbell/s3m/internal/model"
)

const (
	managedTagKey   = "s3m:managed"
	managedTagValue = "true"
	policyName      = "s3m-bucket-access"
)

// ErrIAMAccessDenied signals that the current credentials cannot perform
// IAM user listing. Callers should render a friendly notice rather than
// a raw AWS error. This is expected for bucket-scoped credentials.
var ErrIAMAccessDenied = errors.New("IAM access denied: current credentials cannot list users")

// isAccessDenied reports whether err is an AWS permission denial
// (AccessDenied, AccessDeniedException, or a body-less 403 Forbidden).
func isAccessDenied(err error) bool {
	f := Explain(err)
	return f != nil && f.Kind == KindDenied
}

// iamWorkers bounds concurrent per-user IAM requests, as ListBuckets does for S3.
const iamWorkers = 8

// forEachBounded calls fn for every index in [0, n) using at most iamWorkers goroutines.
func forEachBounded(n int, fn func(idx int)) {
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(iamWorkers, n) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for idx := range jobs {
				fn(idx)
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
}

// summaryError reports that one kind of request failed for several users.
// Its text gives the count and the first cause; it unwraps to the first
// failure, so Explain and errors.Is/As still see the original error.
type summaryError struct {
	msg   string
	first *Failure
}

func (e *summaryError) Error() string { return e.msg }
func (e *summaryError) Unwrap() error { return e.first }

// Summary returns the error text, which is already one plain line built
// from Message, for callers that show errors on screen.
func (e *summaryError) Summary() string { return e.msg }

// summarize returns nil for no errors, otherwise one error of the form
// "<what> for N user(s): <Message of first>".
func summarize(what string, errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	noun := "users"
	if len(errs) == 1 {
		noun = "user"
	}
	first := Explain(errs[0])
	return &summaryError{
		msg:   fmt.Sprintf("%s for %d %s: %s", what, len(errs), noun, Message(first)),
		first: first,
	}
}

// ListManagedUsers returns IAM users tagged with s3m:managed=true.
// Tag checks and key counts are fetched concurrently, at most iamWorkers at a time.
// When some reads fail, the users that could be read are returned together with
// at most one summarised error per kind of read (tags, access keys).
func (c *Client) ListManagedUsers(ctx context.Context) ([]model.User, error) {
	return c.listManagedUsers(ctx, true)
}

func (c *Client) listManagedUsers(ctx context.Context, withKeys bool) ([]model.User, error) {
	var allUsers []iamtypes.User
	var marker *string
	for {
		output, err := c.IAM.ListUsers(ctx, &iam.ListUsersInput{Marker: marker})
		if err != nil {
			if isAccessDenied(err) {
				return nil, ErrIAMAccessDenied
			}
			return nil, fmt.Errorf("could not list users: %w", err)
		}
		if output == nil {
			return nil, errors.New("user list response was empty")
		}
		allUsers = append(allUsers, output.Users...)
		if !output.IsTruncated {
			break
		}
		if output.Marker == nil || awssdk.ToString(output.Marker) == awssdk.ToString(marker) {
			return nil, errors.New("user list pagination did not advance")
		}
		marker = output.Marker
	}

	type result struct {
		user    model.User
		managed bool
		tagErr  error
		keysErr error
	}

	results := make([]result, len(allUsers))
	forEachBounded(len(allUsers), func(idx int) {
		u := allUsers[idx]
		username := awssdk.ToString(u.UserName)
		managed, tagErr := c.managedStatus(ctx, username)
		if tagErr != nil {
			results[idx].tagErr = tagErr
			return
		}
		if !managed {
			return
		}
		r := result{
			user: model.User{
				Name:       username,
				ARN:        awssdk.ToString(u.Arn),
				CreateDate: awssdk.ToTime(u.CreateDate),
			},
			managed: true,
		}
		if withKeys {
			keys, keysErr := c.ListAccessKeys(ctx, username)
			r.user.KeyCount = len(keys)
			r.user.KeyCountKnown = keysErr == nil
			r.keysErr = keysErr
		}
		results[idx] = r
	})

	var users []model.User
	var tagErrs, keyErrs []error
	for _, r := range results {
		if r.tagErr != nil {
			tagErrs = append(tagErrs, r.tagErr)
		}
		if r.keysErr != nil {
			keyErrs = append(keyErrs, r.keysErr)
		}
		if r.managed {
			users = append(users, r.user)
		}
	}
	return users, errors.Join(
		summarize("could not read tags", tagErrs),
		summarize("could not read access keys", keyErrs),
	)
}

func (c *Client) managedStatus(ctx context.Context, username string) (bool, error) {
	tagsOutput, err := c.IAM.ListUserTags(ctx, &iam.ListUserTagsInput{
		UserName: awssdk.String(username),
	})
	if err != nil {
		return false, err
	}
	if tagsOutput == nil {
		return false, errors.New("tag response was empty")
	}
	for _, tag := range tagsOutput.Tags {
		if awssdk.ToString(tag.Key) == managedTagKey && awssdk.ToString(tag.Value) == managedTagValue {
			return true, nil
		}
	}
	return false, nil
}

// PartialUserCreationError identifies a user created before a later step failed.
// The caller must offer recovery instead of retrying CreateUser blindly.
type PartialUserCreationError struct {
	Username, Step string
	Err            error
}

func (e *PartialUserCreationError) Error() string {
	return fmt.Sprintf("User %q was already created; %s failed: %v. Review this user in IAM before retrying. No automatic deletion was performed.", e.Username, e.Step, e.Err)
}
func (e *PartialUserCreationError) Unwrap() error { return e.Err }

// CreateManagedUser creates an IAM user, tags it, creates an access key, and attaches
// a policy granting access to the specified buckets.
func (c *Client) CreateManagedUser(ctx context.Context, username string, accesses []model.BucketAccess) (*model.AccessKey, error) {
	// Create the user
	createOutput, err := c.IAM.CreateUser(ctx, &iam.CreateUserInput{
		UserName: awssdk.String(username),
	})
	if err != nil {
		return nil, fmt.Errorf("could not create user %q: %w", username, err)
	}

	// Tag as managed
	_, err = c.IAM.TagUser(ctx, &iam.TagUserInput{
		UserName: awssdk.String(username),
		Tags: []iamtypes.Tag{
			{Key: awssdk.String(managedTagKey), Value: awssdk.String(managedTagValue)},
		},
	})
	if err != nil {
		return nil, &PartialUserCreationError{Username: username, Step: "tagging", Err: err}
	}

	// Attach bucket access policy
	policyDoc := buildBucketPolicyWithPermissions(accesses)
	policyJSON, err := json.Marshal(policyDoc)
	if err != nil {
		return nil, &PartialUserCreationError{Username: username, Step: "policy preparation", Err: err}
	}
	_, err = c.IAM.PutUserPolicy(ctx, &iam.PutUserPolicyInput{
		UserName:       awssdk.String(username),
		PolicyName:     awssdk.String(policyName),
		PolicyDocument: awssdk.String(string(policyJSON)),
	})
	if err != nil {
		return nil, &PartialUserCreationError{Username: username, Step: "access policy", Err: err}
	}

	// Create access key
	keyOutput, err := c.IAM.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{
		UserName: awssdk.String(username),
	})
	if err != nil {
		return nil, &PartialUserCreationError{Username: username, Step: "access key creation", Err: err}
	}
	if keyOutput == nil || keyOutput.AccessKey == nil {
		return nil, &PartialUserCreationError{Username: username, Step: "access key creation", Err: errors.New("key response was empty")}
	}

	_ = createOutput // used for the CreateUser call

	return &model.AccessKey{
		AccessKeyID:     awssdk.ToString(keyOutput.AccessKey.AccessKeyId),
		SecretAccessKey: awssdk.ToString(keyOutput.AccessKey.SecretAccessKey),
		UserName:        username,
		CreateDate:      awssdk.ToTime(keyOutput.AccessKey.CreateDate),
	}, nil
}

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

// permissionFromActions determines the permission level from a list of IAM actions.
func permissionFromActions(actions []string) model.PermissionLevel {
	actionSet := make(map[string]bool, len(actions))
	for _, a := range actions {
		actionSet[a] = true
	}
	if actionSet["s3:DeleteObject"] {
		return model.PermReadWriteDelete
	}
	if actionSet["s3:PutObject"] {
		return model.PermReadWrite
	}
	return model.PermRead
}

// buildBucketPolicyWithPermissions builds an IAM policy document with one statement per bucket,
// each scoped to the permission level specified in the access list, plus the
// self-read statement.
func buildBucketPolicyWithPermissions(accesses []model.BucketAccess) map[string]interface{} {
	statements := make([]map[string]interface{}, 0, len(accesses))
	for i, a := range accesses {
		statements = append(statements, map[string]interface{}{
			"Sid":    fmt.Sprintf("s3m%d", i),
			"Effect": "Allow",
			"Action": actionsForPermission(a.Permission),
			"Resource": []string{
				fmt.Sprintf("arn:aws:s3:::%s", a.Bucket),
				fmt.Sprintf("arn:aws:s3:::%s/*", a.Bucket),
			},
		})
	}
	statements = append(statements, selfReadStatement())
	return map[string]interface{}{
		// ${aws:username} in the self-read statement requires this version.
		"Version":   "2012-10-17",
		"Statement": statements,
	}
}

// selfReadSid identifies the statement that lets a managed user read its own
// s3m policy, so s3m can show that user what its key may do.
const selfReadSid = "s3mSelfRead"

// selfReadStatement allows the calling user to read only its own IAM user and
// inline policies. ${aws:username} resolves to the caller's user name.
func selfReadStatement() map[string]interface{} {
	return map[string]interface{}{
		"Sid":      selfReadSid,
		"Effect":   "Allow",
		"Action":   []string{"iam:GetUser", "iam:GetUserPolicy", "iam:ListUserPolicies"},
		"Resource": "arn:aws:iam::*:user/${aws:username}",
	}
}

// GetUserBucketAccess retrieves the bucket access list for a user by parsing their
// s3m-bucket-access inline policy.
func (c *Client) GetUserBucketAccess(ctx context.Context, username string) ([]model.BucketAccess, error) {
	accesses, _, err := c.readBucketAccess(ctx, username)
	return accesses, err
}

// readBucketAccess reads and parses a user's s3m policy. found is false when the
// user has no s3m policy (NoSuchEntity), which is not an error.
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
	accesses, err = parseBucketAccess(awssdk.ToString(output.PolicyDocument))
	if err != nil {
		return nil, false, err
	}
	return accesses, true, nil
}

// parseBucketAccess maps a URL-encoded s3m policy document back to bucket access.
// The self-read statement and any non-S3 resources are ignored.
func parseBucketAccess(encoded string) ([]model.BucketAccess, error) {
	docStr, err := url.QueryUnescape(encoded)
	if err != nil {
		return nil, fmt.Errorf("could not decode policy document: %w", err)
	}

	var doc struct {
		Statement []struct {
			Sid      string      `json:"Sid"`
			Action   interface{} `json:"Action"`
			Resource interface{} `json:"Resource"`
		} `json:"Statement"`
	}
	if err := json.Unmarshal([]byte(docStr), &doc); err != nil {
		return nil, fmt.Errorf("could not parse policy document: %w", err)
	}

	var accesses []model.BucketAccess
	for _, stmt := range doc.Statement {
		if stmt.Sid == selfReadSid {
			continue
		}
		actions := toStringSlice(stmt.Action)
		resources := toStringSlice(stmt.Resource)
		perm := permissionFromActions(actions)

		// Extract bucket names from Resource ARNs.
		// Each statement covers one bucket (new format) or multiple (legacy).
		// Legacy statements (no s3m Sid prefix) are classified as read-write-delete.
		isLegacy := !strings.HasPrefix(stmt.Sid, "s3m")

		seen := make(map[string]bool)
		for _, r := range resources {
			if !strings.HasPrefix(r, "arn:aws:s3:::") {
				continue // not a bucket, e.g. an IAM resource
			}
			name := strings.TrimPrefix(r, "arn:aws:s3:::")
			name = strings.TrimSuffix(name, "/*")
			if name != "" && !seen[name] {
				seen[name] = true
				p := perm
				if isLegacy {
					p = model.PermReadWriteDelete
				}
				accesses = append(accesses, model.BucketAccess{
					Bucket:     name,
					Permission: p,
				})
			}
		}
	}
	return accesses, nil
}

// toStringSlice normalises a JSON value that may be a single string or []string.
func toStringSlice(v interface{}) []string {
	switch val := v.(type) {
	case string:
		return []string{val}
	case []interface{}:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// SetUserBucketAccess replaces a user's bucket access policy. If accesses is empty,
// the policy is deleted entirely.
func (c *Client) SetUserBucketAccess(ctx context.Context, username string, accesses []model.BucketAccess) error {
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

	policyDoc := buildBucketPolicyWithPermissions(accesses)
	policyJSON, err := json.Marshal(policyDoc)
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

// ListBucketUsers returns all managed users that have access to the given bucket,
// along with their permission level.
func (c *Client) ListBucketUsers(ctx context.Context, bucketName string) ([]model.UserPermission, error) {
	users, listErr := c.ListManagedUsers(ctx)
	if listErr != nil && len(users) == 0 {
		return nil, listErr
	}

	type result struct {
		perm  model.UserPermission
		found bool
		err   error
	}

	results := make([]result, len(users))
	forEachBounded(len(users), func(idx int) {
		username := users[idx].Name
		accesses, err := c.GetUserBucketAccess(ctx, username)
		if err != nil {
			results[idx].err = err
			return
		}
		for _, a := range accesses {
			if a.Bucket == bucketName {
				results[idx] = result{
					perm: model.UserPermission{
						Username:   username,
						Permission: a.Permission,
					},
					found: true,
				}
				return
			}
		}
	})

	var perms []model.UserPermission
	var errs []error
	for _, r := range results {
		if r.err != nil {
			errs = append(errs, r.err)
		}
		if r.found {
			perms = append(perms, r.perm)
		}
	}

	if fetchErr := summarize("failed to fetch access", errs); fetchErr != nil {
		return perms, errors.Join(listErr, fetchErr)
	}
	return perms, listErr
}

// PartialUserDeletionError reports that DeleteManagedUser stopped at Step.
// The steps listed in Completed were done; the user still exists.
type PartialUserDeletionError struct {
	Username, Step string
	Completed      []string
	Err            error
}

func (e *PartialUserDeletionError) Error() string {
	completed := "nothing"
	if len(e.Completed) > 0 {
		completed = strings.Join(e.Completed, ", ")
	}
	return fmt.Sprintf("Deletion of user %q stopped at %s: %v. Completed: %s. The user still exists; fix the cause and delete again.",
		e.Username, e.Step, e.Err, completed)
}
func (e *PartialUserDeletionError) Unwrap() error { return e.Err }

// DeleteManagedUser removes a user's inline policies, access keys, and the user itself.
// It stops at the first failing step and returns a *PartialUserDeletionError naming
// that step; DeleteUser is never attempted after an earlier step failed.
func (c *Client) DeleteManagedUser(ctx context.Context, username string) error {
	var completed []string
	stop := func(step string, err error) error {
		return &PartialUserDeletionError{Username: username, Step: step, Completed: completed, Err: err}
	}

	// Delete inline policies
	var policies []string
	var marker *string
	for {
		out, err := c.IAM.ListUserPolicies(ctx, &iam.ListUserPoliciesInput{
			UserName: awssdk.String(username),
			Marker:   marker,
		})
		if err != nil {
			return stop("listing policies", err)
		}
		if out == nil {
			return stop("listing policies", errors.New("policy list response was empty"))
		}
		policies = append(policies, out.PolicyNames...)
		if !out.IsTruncated {
			break
		}
		if out.Marker == nil || awssdk.ToString(out.Marker) == awssdk.ToString(marker) {
			return stop("listing policies", errors.New("policy list pagination did not advance"))
		}
		marker = out.Marker
	}
	for _, p := range policies {
		if _, err := c.IAM.DeleteUserPolicy(ctx, &iam.DeleteUserPolicyInput{
			UserName:   awssdk.String(username),
			PolicyName: awssdk.String(p),
		}); err != nil {
			return stop(fmt.Sprintf("removing policy %q", p), err)
		}
		completed = append(completed, fmt.Sprintf("removed policy %q", p))
	}

	// Delete access keys
	keys, err := c.ListAccessKeys(ctx, username)
	if err != nil {
		return stop("listing access keys", err)
	}
	for _, k := range keys {
		if _, err := c.IAM.DeleteAccessKey(ctx, &iam.DeleteAccessKeyInput{
			UserName:    awssdk.String(username),
			AccessKeyId: awssdk.String(k.AccessKeyID),
		}); err != nil {
			return stop(fmt.Sprintf("deleting access key %q", k.AccessKeyID), err)
		}
		completed = append(completed, fmt.Sprintf("deleted access key %q", k.AccessKeyID))
	}

	// Delete the user
	if _, err := c.IAM.DeleteUser(ctx, &iam.DeleteUserInput{
		UserName: awssdk.String(username),
	}); err != nil {
		return stop("deleting the user", err)
	}
	return nil
}

// RotateAccessKey creates a new access key for the user.
// Returns the new key. The caller should offer to delete old keys.
func (c *Client) RotateAccessKey(ctx context.Context, username string) (*model.AccessKey, error) {
	keys, err := c.ListAccessKeys(ctx, username)
	if err != nil {
		return nil, err
	}
	if len(keys) >= 2 {
		return nil, errors.New("two access keys already exist; deactivate and explicitly delete an unused key before creating another")
	}
	keyOutput, err := c.IAM.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{
		UserName: awssdk.String(username),
	})
	if err != nil {
		return nil, fmt.Errorf("could not create new access key for %q: %w", username, err)
	}
	if keyOutput == nil || keyOutput.AccessKey == nil {
		return nil, errors.New("key creation response was empty")
	}

	return &model.AccessKey{
		AccessKeyID:     awssdk.ToString(keyOutput.AccessKey.AccessKeyId),
		SecretAccessKey: awssdk.ToString(keyOutput.AccessKey.SecretAccessKey),
		UserName:        username,
		CreateDate:      awssdk.ToTime(keyOutput.AccessKey.CreateDate),
	}, nil
}

// DeleteAccessKey deletes a specific access key.
func (c *Client) DeleteAccessKey(ctx context.Context, username, accessKeyID string) error {
	_, err := c.IAM.DeleteAccessKey(ctx, &iam.DeleteAccessKeyInput{
		UserName:    awssdk.String(username),
		AccessKeyId: awssdk.String(accessKeyID),
	})
	if err != nil {
		return fmt.Errorf("could not delete access key %q: %w", accessKeyID, err)
	}
	return nil
}

// ListAccessKeys returns access key metadata for a user.
func (c *Client) ListAccessKeys(ctx context.Context, username string) ([]model.AccessKey, error) {
	var keys []model.AccessKey
	var marker *string
	for {
		output, err := c.IAM.ListAccessKeys(ctx, &iam.ListAccessKeysInput{UserName: awssdk.String(username), Marker: marker})
		if err != nil {
			return keys, fmt.Errorf("could not list access keys for %q: %w", username, err)
		}
		if output == nil {
			return keys, errors.New("access key list response was empty")
		}
		for _, k := range output.AccessKeyMetadata {
			keys = append(keys, model.AccessKey{
				AccessKeyID: awssdk.ToString(k.AccessKeyId),
				UserName:    awssdk.ToString(k.UserName),
				CreateDate:  awssdk.ToTime(k.CreateDate),
				Status:      string(k.Status),
			})
		}
		if !output.IsTruncated {
			break
		}
		if output.Marker == nil || awssdk.ToString(output.Marker) == awssdk.ToString(marker) {
			return keys, errors.New("access key pagination did not advance")
		}
		marker = output.Marker
	}
	return keys, nil
}

// SetAccessKeyActive reversibly activates or deactivates an explicitly selected key.
func (c *Client) SetAccessKeyActive(ctx context.Context, username, keyID string, active bool) error {
	updater, ok := c.IAM.(interface {
		UpdateAccessKey(context.Context, *iam.UpdateAccessKeyInput, ...func(*iam.Options)) (*iam.UpdateAccessKeyOutput, error)
	})
	if !ok {
		return errors.New("access key status updates are unavailable")
	}
	status := iamtypes.StatusTypeInactive
	if active {
		status = iamtypes.StatusTypeActive
	}
	_, err := updater.UpdateAccessKey(ctx, &iam.UpdateAccessKeyInput{UserName: awssdk.String(username), AccessKeyId: awssdk.String(keyID), Status: status})
	if err != nil {
		return fmt.Errorf("could not update access key %q: %w", keyID, err)
	}
	return nil
}

// ErrOwnAccessUnavailable means s3m cannot read the caller's own s3m policy:
// the caller is not an IAM user, or the policy cannot be read.
var ErrOwnAccessUnavailable = errors.New("own access unavailable")

// OwnAccessUnavailableError carries the reason own access is unavailable.
// It matches ErrOwnAccessUnavailable with errors.Is and unwraps to the AWS
// error, if any, so Explain still classifies it.
type OwnAccessUnavailableError struct {
	Reason string
	Err    error
}

func (e *OwnAccessUnavailableError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%v: %s: %v", ErrOwnAccessUnavailable, e.Reason, e.Err)
	}
	return fmt.Sprintf("%v: %s", ErrOwnAccessUnavailable, e.Reason)
}
func (e *OwnAccessUnavailableError) Unwrap() error { return e.Err }

// Is reports whether target is ErrOwnAccessUnavailable.
func (e *OwnAccessUnavailableError) Is(target error) bool { return target == ErrOwnAccessUnavailable }

// OwnAccess is what the caller's own s3m policy grants.
type OwnAccess struct {
	Username string
	// Managed is true when the caller has an s3m-bucket-access policy.
	Managed bool
	Buckets []model.BucketAccess
}

// OwnAccess reads the caller's own s3m policy. It works for IAM users whose
// policy includes the self-read statement. For roles, root and federated users
// it returns an *OwnAccessUnavailableError; a denied read returns one wrapping
// the denial. A user without an s3m policy gives Managed=false and no error.
func (c *Client) OwnAccess(ctx context.Context) (OwnAccess, error) {
	arn := c.CallerARN
	if arn == "" {
		if c.STS == nil {
			return OwnAccess{}, &OwnAccessUnavailableError{Reason: "caller identity is unknown"}
		}
		out, err := c.STS.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
		if err != nil {
			return OwnAccess{}, &OwnAccessUnavailableError{Reason: "could not identify the caller", Err: err}
		}
		if out == nil {
			return OwnAccess{}, &OwnAccessUnavailableError{Reason: "caller identity response was empty"}
		}
		arn = awssdk.ToString(out.Arn)
	}
	username, reason := iamUserFromARN(arn)
	if reason != "" {
		return OwnAccess{}, &OwnAccessUnavailableError{Reason: reason}
	}
	accesses, found, err := c.readBucketAccess(ctx, username)
	if err != nil {
		return OwnAccess{}, &OwnAccessUnavailableError{Reason: "could not read own s3m policy", Err: err}
	}
	return OwnAccess{Username: username, Managed: found, Buckets: accesses}, nil
}

// iamUserFromARN returns the user name from an IAM user ARN
// (arn:<partition>:iam::<account>:user/[<path>/]<name>), or a reason it is not one.
func iamUserFromARN(arn string) (username, reason string) {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" {
		return "", "caller identity is not an ARN"
	}
	resource := parts[5]
	switch {
	case parts[2] == "sts" && strings.HasPrefix(resource, "assumed-role/"):
		return "", "credentials belong to an assumed role, not an IAM user"
	case parts[2] == "sts" && strings.HasPrefix(resource, "federated-user/"):
		return "", "credentials belong to a federated user, not an IAM user"
	case parts[2] == "iam" && resource == "root":
		return "", "credentials belong to the account root user"
	case parts[2] != "iam" || !strings.HasPrefix(resource, "user/"):
		return "", "credentials do not belong to an IAM user"
	}
	name := resource[strings.LastIndex(resource, "/")+1:]
	if name == "" {
		return "", "credentials do not belong to an IAM user"
	}
	return name, ""
}

// RefreshManagedPolicies rewrites every managed user's s3m policy with its
// current access unchanged, which adds the self-read statement to policies
// written before it existed. Users without an s3m policy are skipped. It stops
// at the first failure and reports how many users were updated before it.
func (c *Client) RefreshManagedPolicies(ctx context.Context) (updated int, err error) {
	users, err := c.listManagedUsers(ctx, false)
	if err != nil {
		return 0, fmt.Errorf("could not list managed users: %w", err)
	}
	for _, u := range users {
		accesses, found, err := c.readBucketAccess(ctx, u.Name)
		if err != nil {
			return updated, fmt.Errorf("refresh stopped at user %q after %d updated: %w", u.Name, updated, err)
		}
		if !found || len(accesses) == 0 {
			continue
		}
		if err := c.SetUserBucketAccess(ctx, u.Name, accesses); err != nil {
			return updated, fmt.Errorf("refresh stopped at user %q after %d updated: %w", u.Name, updated, err)
		}
		updated++
	}
	return updated, nil
}
