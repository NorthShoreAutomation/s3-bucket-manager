package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/dcorbell/s3m/internal/model"
)

// rawBucketPolicy keeps unrelated policy fields and statements intact.
type rawBucketPolicy struct {
	document   map[string]json.RawMessage
	statements []json.RawMessage
}

// ErrPolicyUnreadable marks a bucket policy read that was denied. Callers may
// show prefixes with unknown public state, but must not change the policy.
var ErrPolicyUnreadable = errors.New("bucket policy not readable with these credentials")

func (c *Client) readBucketPolicy(ctx context.Context, bucket, region string) (rawBucketPolicy, bool, error) {
	out, err := c.S3.GetBucketPolicy(ctx, &s3.GetBucketPolicyInput{Bucket: aws.String(bucket)}, withBucketRegion(region))
	if err != nil {
		if Explain(err).Code == "NoSuchBucketPolicy" {
			return rawBucketPolicy{document: map[string]json.RawMessage{"Version": json.RawMessage(`"2012-10-17"`)}}, false, nil
		}
		if Explain(err).Kind == KindDenied {
			return rawBucketPolicy{}, false, fmt.Errorf("could not read bucket policy for %q: %w: %w", bucket, ErrPolicyUnreadable, err)
		}
		return rawBucketPolicy{}, false, fmt.Errorf("could not read bucket policy for %q: %w", bucket, err)
	}
	if out == nil || out.Policy == nil {
		return rawBucketPolicy{}, false, fmt.Errorf("bucket policy response for %q was empty", bucket)
	}
	var doc map[string]json.RawMessage
	if err = json.Unmarshal([]byte(*out.Policy), &doc); err != nil || doc == nil {
		return rawBucketPolicy{}, false, fmt.Errorf("bucket policy for %q is not a valid JSON object", bucket)
	}
	raw, ok := doc["Statement"]
	if !ok {
		return rawBucketPolicy{}, false, fmt.Errorf("bucket policy for %q has no statements", bucket)
	}
	var statements []json.RawMessage
	if err = json.Unmarshal(raw, &statements); err != nil {
		var single map[string]json.RawMessage
		if json.Unmarshal(raw, &single) != nil || single == nil {
			return rawBucketPolicy{}, false, fmt.Errorf("bucket policy for %q has invalid statements", bucket)
		}
		statements = []json.RawMessage{raw}
	}
	if statements == nil {
		return rawBucketPolicy{}, false, fmt.Errorf("bucket policy for %q has null statements", bucket)
	}
	for _, statement := range statements {
		var fields map[string]json.RawMessage
		if json.Unmarshal(statement, &fields) != nil || len(fields) == 0 {
			return rawBucketPolicy{}, false, fmt.Errorf("bucket policy for %q has an invalid statement", bucket)
		}
		effect := jsonText(fields["Effect"])
		if effect != "Allow" && effect != "Deny" {
			return rawBucketPolicy{}, false, fmt.Errorf("bucket policy for %q has an invalid statement effect", bucket)
		}
		if sid, exists := fields["Sid"]; exists {
			if _, ok := jsonString(sid); !ok {
				return rawBucketPolicy{}, false, fmt.Errorf("bucket policy for %q has an invalid statement identifier", bucket)
			}
		}
	}
	return rawBucketPolicy{document: doc, statements: statements}, true, nil
}

func (policy rawBucketPolicy) encode(statements []json.RawMessage) (string, error) {
	encoded, err := json.Marshal(statements)
	if err != nil {
		return "", err
	}
	policy.document["Statement"] = encoded
	document, err := json.Marshal(policy.document)
	return string(document), err
}

// isPublicPrincipal reports whether a Principal is everyone: "*" or {"AWS":"*"}.
func isPublicPrincipal(raw json.RawMessage) bool {
	if jsonText(raw) == "*" {
		return true
	}
	var principal map[string]json.RawMessage
	if json.Unmarshal(raw, &principal) != nil {
		return false
	}
	return containsString(principal["AWS"], "*")
}

func publicPrefixSID(prefix string) string { return "s3m-public-" + strings.TrimSuffix(prefix, "/") }

// publicPrefixResource is the object ARN pattern s3m's public grant for prefix
// covers. The empty prefix is the whole bucket.
func publicPrefixResource(partition, bucket, prefix string) string {
	return fmt.Sprintf("arn:%s:s3:::%s/%s*", partition, bucket, prefix)
}

// ErrInvalidPrefix means a prefix would widen a public grant beyond the
// folder the user named, or is not a folder.
var ErrInvalidPrefix = errors.New("invalid prefix for a public grant")

// ValidatePublicPrefix accepts the empty prefix (the whole bucket) or a
// folder prefix ending in "/". It rejects the IAM wildcard and variable
// characters * ? $ { and control characters, which would make the grant's
// resource pattern match more than the folder. Nothing is escaped.
func ValidatePublicPrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	for _, r := range prefix {
		if r == '*' || r == '?' || r == '$' || r == '{' || unicode.IsControl(r) {
			return fmt.Errorf("%w: %q contains %q; wildcards, policy variables and control characters are not allowed", ErrInvalidPrefix, prefix, r)
		}
	}
	if !strings.HasSuffix(prefix, "/") {
		return fmt.Errorf("%w: %q must end with \"/\"; without it the grant also covers every key that starts with the same letters", ErrInvalidPrefix, prefix)
	}
	return nil
}

// ErrForeignPublicStatements means the bucket policy already holds public
// Allow statements that s3m did not write. Loosening the public access block
// for a new grant would also switch those on, so s3m refuses.
var ErrForeignPublicStatements = errors.New("bucket policy has public statements s3m did not write")

// ForeignPublicStatementsError names those statements by Sid, or by position
// when a statement has no Sid. It matches ErrForeignPublicStatements.
type ForeignPublicStatementsError struct {
	Bucket string
	Sids   []string
}

func (e *ForeignPublicStatementsError) Error() string {
	return fmt.Sprintf("bucket %q has public statements s3m did not write (%s); making a folder public would also activate them, so nothing was changed. Review the bucket policy in the S3 console",
		e.Bucket, strings.Join(e.Sids, ", "))
}

// Is reports whether target is ErrForeignPublicStatements.
func (e *ForeignPublicStatementsError) Is(target error) bool {
	return target == ErrForeignPublicStatements
}

// isManagedPublicGrant reports whether a statement is exactly a public read
// grant as s3m writes it, for a folder prefix (with or without the trailing
// slash older versions allowed) or the whole bucket.
func isManagedPublicGrant(fields map[string]json.RawMessage, partition, bucket string) bool {
	if extraKeys(fields, "Sid", "Effect", "Principal", "Action", "Resource") != "" {
		return false
	}
	sid := jsonText(fields["Sid"])
	if !strings.HasPrefix(sid, "s3m-public-") || jsonText(fields["Effect"]) != "Allow" || !isPublicPrincipal(fields["Principal"]) {
		return false
	}
	actions, ok := jsonStrings(fields["Action"])
	if !ok || !slices.Equal(sortedUnique(actions), []string{"s3:GetObject"}) {
		return false
	}
	resources, ok := jsonStrings(fields["Resource"])
	if !ok || len(resources) != 1 {
		return false
	}
	name := strings.TrimPrefix(sid, "s3m-public-")
	if name == "" {
		return resources[0] == publicPrefixResource(partition, bucket, "")
	}
	// An older s3m wrote grants for prefixes it now refuses, such as "*" or
	// "${aws:username}". Those cover more than one folder, so they count
	// as foreign: s3m must not switch them back on by loosening the block.
	if ValidatePublicPrefix(name+"/") != nil {
		return false
	}
	return resources[0] == publicPrefixResource(partition, bucket, name+"/") ||
		resources[0] == publicPrefixResource(partition, bucket, name)
}

// isPublicAllow reports whether a statement allows anyone: Effect Allow with
// Principal "*" or {"AWS":"*"}, or any Allow with NotPrincipal.
func isPublicAllow(fields map[string]json.RawMessage) bool {
	if jsonText(fields["Effect"]) != "Allow" {
		return false
	}
	if _, ok := fields["NotPrincipal"]; ok {
		return true
	}
	return isPublicPrincipal(fields["Principal"])
}

// statementLabel names a statement by Sid, or by position when it has none.
func statementLabel(fields map[string]json.RawMessage, index int) string {
	if sid := jsonText(fields["Sid"]); sid != "" {
		return fmt.Sprintf("%q", sid)
	}
	return fmt.Sprintf("statement #%d", index+1)
}

// GetPrefixAccessStatus reports explicit s3m-managed read grants, not
// reachability. Any public Allow statement with the folder's s3m Sid makes
// the folder public. When isManagedPublicGrant rejects that statement (it
// was edited outside s3m) the entry is also Customised: SetPrefixPublic
// treats it as foreign, and RemovePublicGrants still removes it by Sid.
//
// When the policy read is denied it returns one entry per prefix with
// Known=false together with an error wrapping ErrPolicyUnreadable. Callers
// that only check err therefore still fail closed; callers that can show an
// unknown state test errors.Is(err, ErrPolicyUnreadable) and keep the entries.
// Any other failure returns no entries.
func (c *Client) GetPrefixAccessStatus(ctx context.Context, bucket, region string, prefixes []string) ([]model.PrefixAccess, error) {
	policy, _, err := c.readBucketPolicy(ctx, bucket, region)
	if errors.Is(err, ErrPolicyUnreadable) {
		unknown := make([]model.PrefixAccess, 0, len(prefixes))
		for _, prefix := range prefixes {
			unknown = append(unknown, model.PrefixAccess{Prefix: prefix})
		}
		return unknown, err
	}
	if err != nil {
		return nil, err
	}
	partition := c.partition()
	accesses := make([]model.PrefixAccess, 0, len(prefixes))
	for _, prefix := range prefixes {
		access := model.PrefixAccess{Prefix: prefix, Known: true}
		for _, raw := range policy.statements {
			statement := statementFields(raw)
			if jsonText(statement["Sid"]) == publicPrefixSID(prefix) && isPublicAllow(statement) {
				access.IsPublic = true
				access.Customised = !isManagedPublicGrant(statement, partition, bucket)
				break
			}
		}
		accesses = append(accesses, access)
	}
	return accesses, nil
}

// SetPrefixPublic reads and validates policy before changing public settings.
// It rejects a prefix that would widen the grant (ErrInvalidPrefix) and a
// bucket policy that already holds public statements s3m did not write
// (ErrForeignPublicStatements), in both cases before changing anything.
func (c *Client) SetPrefixPublic(ctx context.Context, bucket, prefix, region string) error {
	if err := ValidatePublicPrefix(prefix); err != nil {
		return err
	}
	policy, _, err := c.readBucketPolicy(ctx, bucket, region)
	if err != nil {
		return err
	}
	partition := c.partition()
	var foreign []string
	for i, statement := range policy.statements {
		fields := statementFields(statement)
		if isPublicAllow(fields) && !isManagedPublicGrant(fields, partition, bucket) {
			foreign = append(foreign, statementLabel(fields, i))
		}
	}
	if len(foreign) > 0 {
		return &ForeignPublicStatementsError{Bucket: bucket, Sids: foreign}
	}
	sid := publicPrefixSID(prefix)
	filtered := make([]json.RawMessage, 0, len(policy.statements)+1)
	for _, statement := range policy.statements {
		if jsonText(statementFields(statement)["Sid"]) != sid {
			filtered = append(filtered, statement)
		}
	}
	grant, err := json.Marshal(map[string]string{"Sid": sid, "Effect": "Allow", "Principal": "*", "Action": "s3:GetObject", "Resource": publicPrefixResource(partition, bucket, prefix)})
	if err != nil {
		return fmt.Errorf("could not build public grant: %w", err)
	}
	filtered = append(filtered, grant)
	encoded, err := policy.encode(filtered)
	if err != nil {
		return fmt.Errorf("could not build bucket policy: %w", err)
	}
	previous, readErr := c.readPublicAccessBlock(ctx, bucket, region)
	previousKnown := readErr == nil
	_, err = c.S3.PutPublicAccessBlock(ctx, &s3.PutPublicAccessBlockInput{Bucket: aws.String(bucket), PublicAccessBlockConfiguration: &s3types.PublicAccessBlockConfiguration{BlockPublicAcls: aws.Bool(true), BlockPublicPolicy: aws.Bool(false), IgnorePublicAcls: aws.Bool(true), RestrictPublicBuckets: aws.Bool(false)}}, withBucketRegion(region))
	if err != nil {
		return fmt.Errorf("could not update public access settings: %w", err)
	}
	_, err = c.S3.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(encoded)}, withBucketRegion(region))
	if err == nil {
		return nil
	}
	if !previousKnown {
		return &PublicSettingsLoosenedError{Prefix: prefix, Err: fmt.Errorf("public access block settings changed, but the requested grant for %q was not applied; previous settings were unreadable, so they were not restored: %w", prefix, err)}
	}
	if restoreErr := c.restorePublicAccessBlock(ctx, bucket, region, previous); restoreErr != nil {
		return &PublicSettingsLoosenedError{Prefix: prefix, Err: fmt.Errorf("the requested grant for %q was not applied, and public access block settings could not be restored; they remain loosened: %w", prefix, errors.Join(err, restoreErr))}
	}
	return fmt.Errorf("the requested grant for %q was not applied; public access block settings were restored: %w", prefix, err)
}

const restoreTimeout = 30 * time.Second

// readPublicAccessBlock returns the bucket's current block configuration.
// A nil configuration with a nil error means none is set.
func (c *Client) readPublicAccessBlock(ctx context.Context, bucket, region string) (*s3types.PublicAccessBlockConfiguration, error) {
	out, err := c.S3.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{Bucket: aws.String(bucket)}, withBucketRegion(region))
	if err != nil {
		if Explain(err).Code == "NoSuchPublicAccessBlockConfiguration" {
			return nil, nil
		}
		return nil, fmt.Errorf("cannot read public settings for %q: %w", bucket, err)
	}
	if out == nil || out.PublicAccessBlockConfiguration == nil {
		return nil, fmt.Errorf("public settings response for %q was empty", bucket)
	}
	return out.PublicAccessBlockConfiguration, nil
}

// PublicAccessStatus reports bucket-level block settings, not object reachability.
// allowed means the four public-access protections are not all enabled.
// Errors remain unknown; only an explicit missing configuration counts as known.
func (c *Client) PublicAccessStatus(ctx context.Context, bucket, region string) (allowed, known bool, err error) {
	p, err := c.readPublicAccessBlock(ctx, bucket, region)
	if err != nil {
		return false, false, err
	}
	if p == nil {
		return true, true, nil
	}
	allBlocked := aws.ToBool(p.BlockPublicAcls) && aws.ToBool(p.IgnorePublicAcls) && aws.ToBool(p.BlockPublicPolicy) && aws.ToBool(p.RestrictPublicBuckets)
	return !allBlocked, true, nil
}

// restorePublicAccessBlock puts back previous, or removes the configuration
// when there was none. It runs even if ctx was cancelled.
func (c *Client) restorePublicAccessBlock(ctx context.Context, bucket, region string, previous *s3types.PublicAccessBlockConfiguration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreTimeout)
	defer cancel()
	if previous == nil {
		_, err := c.S3.DeletePublicAccessBlock(ctx, &s3.DeletePublicAccessBlockInput{Bucket: aws.String(bucket)}, withBucketRegion(region))
		return err
	}
	_, err := c.S3.PutPublicAccessBlock(ctx, &s3.PutPublicAccessBlockInput{Bucket: aws.String(bucket), PublicAccessBlockConfiguration: previous}, withBucketRegion(region))
	return err
}

// SetPrefixPrivate removes only the named s3m-managed public grant.
func (c *Client) SetPrefixPrivate(ctx context.Context, bucket, prefix, region string) error {
	_, err := c.RemovePublicGrants(ctx, bucket, []string{prefix}, region)
	return err
}

// RemovePublicGrant removes the s3m public grant for prefix and reports
// whether there was one. removed=false with a nil error means nothing changed.
func (c *Client) RemovePublicGrant(ctx context.Context, bucket, prefix, region string) (removed bool, err error) {
	sids, err := c.RemovePublicGrants(ctx, bucket, []string{prefix}, region)
	return len(sids) > 0, err
}

// SetPrefixesPrivate preserves every unrelated statement and reports partial changes.
func (c *Client) SetPrefixesPrivate(ctx context.Context, bucket string, prefixes []string, region string) error {
	_, err := c.RemovePublicGrants(ctx, bucket, prefixes, region)
	return err
}

// RemovePublicGrants removes the s3m public grants for prefixes, keeping every
// other statement, and returns the Sids it removed. When no public Allow
// statement remains it turns all four public access block settings back on.
func (c *Client) RemovePublicGrants(ctx context.Context, bucket string, prefixes []string, region string) ([]string, error) {
	policy, exists, err := c.readBucketPolicy(ctx, bucket, region)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}
	sids := make(map[string]bool, len(prefixes))
	for _, prefix := range prefixes {
		sids[publicPrefixSID(prefix)] = true
	}
	filtered := make([]json.RawMessage, 0, len(policy.statements))
	var removed []string
	stillPublic := false
	for _, statement := range policy.statements {
		fields := statementFields(statement)
		if sid := jsonText(fields["Sid"]); sids[sid] {
			removed = append(removed, sid)
			continue
		}
		filtered = append(filtered, statement)
		stillPublic = stillPublic || isPublicAllow(fields)
	}
	if len(removed) == 0 {
		return nil, nil
	}
	if len(filtered) == 0 {
		_, err = c.S3.DeleteBucketPolicy(ctx, &s3.DeleteBucketPolicyInput{Bucket: aws.String(bucket)}, withBucketRegion(region))
		if err != nil {
			return nil, fmt.Errorf("could not remove managed public grants: %w", err)
		}
	} else {
		encoded, err := policy.encode(filtered)
		if err != nil {
			return nil, fmt.Errorf("could not build bucket policy: %w", err)
		}
		_, err = c.S3.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(encoded)}, withBucketRegion(region))
		if err != nil {
			return nil, fmt.Errorf("could not remove selected managed public grants: %w", err)
		}
	}
	if stillPublic {
		return removed, nil
	}
	_, err = c.S3.PutPublicAccessBlock(ctx, &s3.PutPublicAccessBlockInput{Bucket: aws.String(bucket), PublicAccessBlockConfiguration: &s3types.PublicAccessBlockConfiguration{BlockPublicAcls: aws.Bool(true), BlockPublicPolicy: aws.Bool(true), IgnorePublicAcls: aws.Bool(true), RestrictPublicBuckets: aws.Bool(true)}}, withBucketRegion(region))
	if err != nil {
		return removed, fmt.Errorf("managed public grants were removed, but public access blocks could not be restored: %w", err)
	}
	return removed, nil
}

// PublicSettingsLoosenedError reports that SetPrefixPublic loosened the
// bucket's Block Public Access settings, did not apply the grant, and could
// not put the previous settings back.
type PublicSettingsLoosenedError struct {
	Prefix string
	Err    error
}

func (e *PublicSettingsLoosenedError) Error() string { return e.Err.Error() }
func (e *PublicSettingsLoosenedError) Unwrap() error { return e.Err }
