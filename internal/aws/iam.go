package aws

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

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

	// ManagedTag is the IAM user tag that marks users s3m manages.
	ManagedTag = managedTagKey + "=" + managedTagValue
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

// SummaryError reports that one kind of request failed for Count users and
// keeps only the first error. First is Explain of that error, so it is a
// *Failure even when the error did not come from AWS (a
// CustomisedPolicyError, for example, has Kind KindOther). Error returns
// the raw text, for --debug and the details view; errtext words it for
// display. Unwrap returns First, so errors.Is and errors.As reach the
// original error through it.
type SummaryError struct {
	What  string // what failed, such as "could not read tags"
	Count int
	First *Failure
}

func (e *SummaryError) Error() string {
	noun := "users"
	if e.Count == 1 {
		noun = "user"
	}
	return fmt.Sprintf("%s for %d %s: %v", e.What, e.Count, noun, e.First)
}
func (e *SummaryError) Unwrap() error { return e.First }

// summarize returns nil for no errors, otherwise one *SummaryError.
func summarize(what string, errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	return &SummaryError{What: what, Count: len(errs), First: Explain(errs[0])}
}

// ListManagedUsers returns IAM users tagged with s3m:managed=true.
// Tag checks and key counts are fetched concurrently, at most poolWorkers at a time.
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
				return nil, fmt.Errorf("%w: %w", ErrIAMAccessDenied, err)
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

// ErrNotManagedUser means s3m refused to change an IAM user that does not
// carry the s3m:managed=true tag, or whose tags could not be read.
var ErrNotManagedUser = errors.New("user is not managed by s3m")

// NotManagedUserError names the refused user. Err is the tag read failure,
// if any; it unwraps to it so Explain still classifies a denial.
type NotManagedUserError struct {
	Username string
	Err      error
}

func (e *NotManagedUserError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("could not confirm that user %q is managed by s3m, so nothing was changed: %v", e.Username, e.Err)
	}
	return fmt.Sprintf("user %q is not managed by s3m (no %s tag); s3m only changes users it manages, so nothing was changed", e.Username, ManagedTag)
}

func (e *NotManagedUserError) Unwrap() error { return e.Err }

// Is reports whether target is ErrNotManagedUser.
func (e *NotManagedUserError) Is(target error) bool { return target == ErrNotManagedUser }

// requireManaged returns nil only when username is tagged s3m:managed=true.
// A tag read that fails also refuses (fail closed).
func (c *Client) requireManaged(ctx context.Context, username string) error {
	managed, err := c.managedStatus(ctx, username)
	if err != nil {
		return &NotManagedUserError{Username: username, Err: err}
	}
	if !managed {
		return &NotManagedUserError{Username: username}
	}
	return nil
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
	key, _, err := c.CreateManagedUserReport(ctx, username, accesses)
	return key, err
}

// CreateManagedUserReport is CreateManagedUser, and also reports whether the
// self-read statement was left out of the policy to fit IAM's size limit.
func (c *Client) CreateManagedUserReport(ctx context.Context, username string, accesses []model.BucketAccess) (*model.AccessKey, AccessWrite, error) {
	key, omitted, err := c.createManagedUser(ctx, username, accesses)
	return key, AccessWrite{SelfReadOmitted: omitted}, err
}

func (c *Client) createManagedUser(ctx context.Context, username string, accesses []model.BucketAccess) (*model.AccessKey, bool, error) {
	if err := validateAccesses(accesses); err != nil {
		return nil, false, err
	}
	// Create the user
	createOutput, err := c.IAM.CreateUser(ctx, &iam.CreateUserInput{
		UserName: awssdk.String(username),
	})
	if err != nil {
		return nil, false, fmt.Errorf("could not create user %q: %w", username, err)
	}

	// Tag as managed
	_, err = c.IAM.TagUser(ctx, &iam.TagUserInput{
		UserName: awssdk.String(username),
		Tags: []iamtypes.Tag{
			{Key: awssdk.String(managedTagKey), Value: awssdk.String(managedTagValue)},
		},
	})
	if err != nil {
		return nil, false, &PartialUserCreationError{Username: username, Step: "tagging", Err: err}
	}

	// Attach bucket access policy
	omitted, err := c.putBucketPolicy(ctx, username, accesses)
	if errors.Is(err, errBuildPolicy) {
		return nil, false, &PartialUserCreationError{Username: username, Step: "policy preparation", Err: err}
	}
	if err != nil {
		return nil, false, &PartialUserCreationError{Username: username, Step: "access policy", Err: err}
	}

	// Create access key
	keyOutput, err := c.IAM.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{
		UserName: awssdk.String(username),
	})
	if err != nil {
		return nil, false, &PartialUserCreationError{Username: username, Step: "access key creation", Err: err}
	}
	if keyOutput == nil || keyOutput.AccessKey == nil {
		return nil, false, &PartialUserCreationError{Username: username, Step: "access key creation", Err: errors.New("key response was empty")}
	}

	_ = createOutput // used for the CreateUser call

	return &model.AccessKey{
		AccessKeyID:     awssdk.ToString(keyOutput.AccessKey.AccessKeyId),
		SecretAccessKey: awssdk.ToString(keyOutput.AccessKey.SecretAccessKey),
		UserName:        username,
		CreateDate:      awssdk.ToTime(keyOutput.AccessKey.CreateDate),
	}, omitted, nil
}

// ListBucketUsers returns all managed users that have access to the given bucket,
// along with their permission level.
func (c *Client) ListBucketUsers(ctx context.Context, bucketName string) ([]model.UserPermission, error) {
	users, listErr := c.ListManagedUsers(ctx)
	if listErr != nil && len(users) == 0 {
		return nil, listErr
	}

	type result struct {
		perm       model.UserPermission
		found      bool
		err        error
		customised error
	}

	results := make([]result, len(users))
	forEachBounded(len(users), func(idx int) {
		username := users[idx].Name
		accesses, err := c.GetUserBucketAccess(ctx, username)
		if errors.Is(err, ErrCustomisedPolicy) {
			// Show the s3m grants, but say the policy holds more.
			results[idx].customised = err
		} else if err != nil {
			results[idx].err = err
			return
		}
		for _, a := range accesses {
			if a.Bucket == bucketName {
				results[idx].perm = model.UserPermission{
					Username:   username,
					Permission: a.Permission,
				}
				results[idx].found = true
				return
			}
		}
	})

	var perms []model.UserPermission
	var errs, customised []error
	for _, r := range results {
		if r.err != nil {
			errs = append(errs, r.err)
		}
		if r.customised != nil {
			customised = append(customised, r.customised)
		}
		if r.found {
			perms = append(perms, r.perm)
		}
	}

	fetchErr := summarize("failed to fetch access", errs)
	customErr := summarize("found a customised policy (edit in IAM)", customised)
	if fetchErr != nil || customErr != nil {
		return perms, errors.Join(listErr, fetchErr, customErr)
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
//
// It refuses a user without the s3m:managed=true tag (ErrNotManagedUser)
// before making any change.
func (c *Client) DeleteManagedUser(ctx context.Context, username string) error {
	if err := c.requireManaged(ctx, username); err != nil {
		return err
	}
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
// It refuses a user that is not managed by s3m.
func (c *Client) RotateAccessKey(ctx context.Context, username string) (*model.AccessKey, error) {
	if err := c.requireManaged(ctx, username); err != nil {
		return nil, err
	}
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

// DeleteAccessKey deletes a specific access key of a user managed by s3m.
func (c *Client) DeleteAccessKey(ctx context.Context, username, accessKeyID string) error {
	if err := c.requireManaged(ctx, username); err != nil {
		return err
	}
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
	if err := c.requireManaged(ctx, username); err != nil {
		return err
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
	// Managed is true when the caller has an s3m-bucket-access policy that
	// s3m wrote unchanged, so its grants can be trusted.
	Managed bool
	// Customised is true when the policy holds statements s3m did not write,
	// such as a Deny or a Condition. Managed is then false and Buckets lists
	// only the s3m grants, which other statements may override.
	Customised bool
	Buckets    []model.BucketAccess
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
	if errors.Is(err, ErrCustomisedPolicy) {
		return OwnAccess{Username: username, Customised: true, Buckets: accesses}, nil
	}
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

// RefreshResult reports what RefreshManagedPolicies did.
type RefreshResult struct {
	// Updated counts the policies rewritten.
	Updated int
	// Customised names users whose policy was left alone because it holds
	// statements s3m did not write.
	Customised []string
	// SelfReadOmitted names users whose rewritten policy left out the
	// self-read statement to fit IAM's size limit (see SelfReadOmittedNote).
	SelfReadOmitted []string
	// Skipped names users whose policy could not be read or rewritten; the
	// error returned with the result says why.
	Skipped []string
}

// RefreshManagedPolicies rewrites every managed user's s3m policy with its
// current access unchanged, which adds the current self-read statement. Users
// without an s3m policy are skipped. Users with a customised policy are skipped
// and listed in the result; the others are still refreshed. A user whose
// policy cannot be read or written is skipped too and the refresh goes on,
// because each user is independent; the error then names every skipped user
// and wraps the first failure, so it is still classified. When ctx is
// cancelled it stops at once and returns an error wrapping ctx.Err() with
// the count updated so far; the users not yet tried are not listed.
func (c *Client) RefreshManagedPolicies(ctx context.Context) (RefreshResult, error) {
	var res RefreshResult
	users, err := c.listManagedUsers(ctx, false)
	if err != nil {
		return res, fmt.Errorf("could not list managed users: %w", err)
	}
	var first error
	cancelled := func() (RefreshResult, error) {
		if len(res.Skipped) > 0 {
			return res, fmt.Errorf("refresh cancelled after %d updated, with %s skipped (%s): %w",
				res.Updated, plural(len(res.Skipped), "user"), quotedNames(res.Skipped, 5), ctx.Err())
		}
		return res, fmt.Errorf("refresh cancelled after %d updated: %w", res.Updated, ctx.Err())
	}
	skip := func(name string, err error) {
		res.Skipped = append(res.Skipped, name)
		if first == nil {
			first = err
		}
	}
	for _, u := range users {
		if ctx.Err() != nil {
			return cancelled()
		}
		accesses, found, err := c.readBucketAccess(ctx, u.Name)
		if errors.Is(err, ErrCustomisedPolicy) {
			res.Customised = append(res.Customised, u.Name)
			continue
		}
		if err != nil && ctx.Err() != nil {
			return cancelled()
		}
		if err != nil {
			skip(u.Name, err)
			continue
		}
		if !found || len(accesses) == 0 {
			continue
		}
		written, err := c.writeBucketAccess(ctx, u.Name, accesses)
		if err != nil && ctx.Err() != nil {
			// The write may or may not have landed; either way the user's
			// access is unchanged, so it is neither updated nor skipped.
			return cancelled()
		}
		if err != nil {
			skip(u.Name, err)
			continue
		}
		if written.SelfReadOmitted {
			res.SelfReadOmitted = append(res.SelfReadOmitted, u.Name)
		}
		res.Updated++
	}
	if first == nil {
		return res, nil
	}
	return res, fmt.Errorf("refresh skipped %s (%s) and updated %d: %w",
		plural(len(res.Skipped), "user"), quotedNames(res.Skipped, 5), res.Updated, first)
}

// quotedNames lists up to limit names, quoted, and counts the rest.
func quotedNames(names []string, limit int) string {
	shown := names
	if len(shown) > limit {
		shown = shown[:limit]
	}
	quoted := make([]string, len(shown))
	for i, n := range shown {
		quoted[i] = strconv.Quote(n)
	}
	text := strings.Join(quoted, ", ")
	if more := len(names) - len(shown); more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
