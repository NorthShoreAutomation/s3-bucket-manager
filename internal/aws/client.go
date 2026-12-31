package aws

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// S3API defines the S3 operations used by s3m.
type S3API interface {
	ListBuckets(ctx context.Context, params *s3.ListBucketsInput, optFns ...func(*s3.Options)) (*s3.ListBucketsOutput, error)
	CreateBucket(ctx context.Context, params *s3.CreateBucketInput, optFns ...func(*s3.Options)) (*s3.CreateBucketOutput, error)
	DeleteBucket(ctx context.Context, params *s3.DeleteBucketInput, optFns ...func(*s3.Options)) (*s3.DeleteBucketOutput, error)
	GetBucketLocation(ctx context.Context, params *s3.GetBucketLocationInput, optFns ...func(*s3.Options)) (*s3.GetBucketLocationOutput, error)
	HeadBucket(ctx context.Context, params *s3.HeadBucketInput, optFns ...func(*s3.Options)) (*s3.HeadBucketOutput, error)
	PutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	ListObjectsV2(ctx context.Context, params *s3.ListObjectsV2Input, optFns ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
	DeleteObject(ctx context.Context, params *s3.DeleteObjectInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
	DeleteObjects(ctx context.Context, params *s3.DeleteObjectsInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectsOutput, error)
	ListObjectVersions(ctx context.Context, params *s3.ListObjectVersionsInput, optFns ...func(*s3.Options)) (*s3.ListObjectVersionsOutput, error)
	GetPublicAccessBlock(ctx context.Context, params *s3.GetPublicAccessBlockInput, optFns ...func(*s3.Options)) (*s3.GetPublicAccessBlockOutput, error)
	PutPublicAccessBlock(ctx context.Context, params *s3.PutPublicAccessBlockInput, optFns ...func(*s3.Options)) (*s3.PutPublicAccessBlockOutput, error)
	DeletePublicAccessBlock(ctx context.Context, params *s3.DeletePublicAccessBlockInput, optFns ...func(*s3.Options)) (*s3.DeletePublicAccessBlockOutput, error)
	GetBucketPolicy(ctx context.Context, params *s3.GetBucketPolicyInput, optFns ...func(*s3.Options)) (*s3.GetBucketPolicyOutput, error)
	PutBucketPolicy(ctx context.Context, params *s3.PutBucketPolicyInput, optFns ...func(*s3.Options)) (*s3.PutBucketPolicyOutput, error)
	DeleteBucketPolicy(ctx context.Context, params *s3.DeleteBucketPolicyInput, optFns ...func(*s3.Options)) (*s3.DeleteBucketPolicyOutput, error)
	GetObject(ctx context.Context, params *s3.GetObjectInput, optFns ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	HeadObject(ctx context.Context, params *s3.HeadObjectInput, optFns ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	CreateMultipartUpload(ctx context.Context, params *s3.CreateMultipartUploadInput, optFns ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error)
	UploadPart(ctx context.Context, params *s3.UploadPartInput, optFns ...func(*s3.Options)) (*s3.UploadPartOutput, error)
	CompleteMultipartUpload(ctx context.Context, params *s3.CompleteMultipartUploadInput, optFns ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error)
	AbortMultipartUpload(ctx context.Context, params *s3.AbortMultipartUploadInput, optFns ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error)
}

// IAMAPI defines the IAM operations used by s3m.
type IAMAPI interface {
	CreateUser(ctx context.Context, params *iam.CreateUserInput, optFns ...func(*iam.Options)) (*iam.CreateUserOutput, error)
	DeleteUser(ctx context.Context, params *iam.DeleteUserInput, optFns ...func(*iam.Options)) (*iam.DeleteUserOutput, error)
	ListUsers(ctx context.Context, params *iam.ListUsersInput, optFns ...func(*iam.Options)) (*iam.ListUsersOutput, error)
	TagUser(ctx context.Context, params *iam.TagUserInput, optFns ...func(*iam.Options)) (*iam.TagUserOutput, error)
	GetUser(ctx context.Context, params *iam.GetUserInput, optFns ...func(*iam.Options)) (*iam.GetUserOutput, error)
	CreateAccessKey(ctx context.Context, params *iam.CreateAccessKeyInput, optFns ...func(*iam.Options)) (*iam.CreateAccessKeyOutput, error)
	DeleteAccessKey(ctx context.Context, params *iam.DeleteAccessKeyInput, optFns ...func(*iam.Options)) (*iam.DeleteAccessKeyOutput, error)
	ListAccessKeys(ctx context.Context, params *iam.ListAccessKeysInput, optFns ...func(*iam.Options)) (*iam.ListAccessKeysOutput, error)
	PutUserPolicy(ctx context.Context, params *iam.PutUserPolicyInput, optFns ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error)
	DeleteUserPolicy(ctx context.Context, params *iam.DeleteUserPolicyInput, optFns ...func(*iam.Options)) (*iam.DeleteUserPolicyOutput, error)
	ListUserPolicies(ctx context.Context, params *iam.ListUserPoliciesInput, optFns ...func(*iam.Options)) (*iam.ListUserPoliciesOutput, error)
	ListUserTags(ctx context.Context, params *iam.ListUserTagsInput, optFns ...func(*iam.Options)) (*iam.ListUserTagsOutput, error)
	GetUserPolicy(ctx context.Context, params *iam.GetUserPolicyInput, optFns ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error)
}

// STSAPI defines the STS operations used by s3m.
type STSAPI interface {
	GetCallerIdentity(ctx context.Context, params *sts.GetCallerIdentityInput, optFns ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// CloudWatchAPI defines the CloudWatch operations used by s3m.
type CloudWatchAPI interface {
	GetMetricStatistics(ctx context.Context, params *cloudwatch.GetMetricStatisticsInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricStatisticsOutput, error)
}

// Client wraps AWS service clients.
type Client struct {
	S3                 S3API
	IAM                IAMAPI
	STS                STSAPI
	CloudWatch         CloudWatchAPI
	Region             string
	Profile            string // the shared-config profile in use, as the SDK resolved it
	Account            string
	PresignS3          PresignGetObjectAPI
	Credentials        aws.CredentialsProvider
	CurrentAccessKeyID string
	// CallerARN is the ARN from GetCallerIdentity at startup; empty if unknown.
	CallerARN string

	// probesOff disables access probes for the session; see DisableProbes.
	probesOff atomic.Bool
}

// configuredClient loads the AWS config for profile and region and builds the
// service clients, without sending any request. Probes are off when S3
// requests go to a custom endpoint.
func configuredClient(ctx context.Context, profile, region string) (*Client, aws.Config, error) {
	var opts []func(*config.LoadOptions) error

	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}

	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, aws.Config{}, fmt.Errorf("unable to load AWS config: %w", err)
	}

	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	profile = loadedProfile(cfg).Profile
	cfg.Credentials = withProcessErrors(cfg.Credentials, profile)

	s3Client := s3.NewFromConfig(cfg)
	c := &Client{
		S3:          s3Client,
		IAM:         iam.NewFromConfig(cfg),
		STS:         sts.NewFromConfig(cfg),
		CloudWatch:  cloudwatch.NewFromConfig(cfg),
		Region:      cfg.Region,
		Profile:     profile,
		PresignS3:   s3.NewPresignClient(s3Client),
		Credentials: cfg.Credentials,
	}
	// An S3-compatible server may not honour If-Match, so probes could
	// write. The S3 client's own BaseEndpoint also covers an endpoint_url
	// from a services section of the shared config, which never reaches
	// cfg.BaseEndpoint.
	if customEndpointConfigured(cfg, os.Getenv) || s3Client.Options().BaseEndpoint != nil {
		c.DisableProbes()
	}
	return c, cfg, nil
}

// loadedProfile returns the shared config the SDK loaded, or a profile
// named "default" when it loaded none. The SDK takes --profile, then AWS_PROFILE,
// then AWS_DEFAULT_PROFILE, then default; a missing section is an error for
// the first two and is silently skipped for the others, so the name is read
// from what the SDK loaded rather than from the environment.
func loadedProfile(cfg aws.Config) config.SharedConfig {
	for _, src := range cfg.ConfigSources {
		if shared, ok := src.(config.SharedConfig); ok && shared.Profile != "" {
			return shared
		}
	}
	return config.SharedConfig{Profile: "default"}
}

// NewClient creates an AWS client with the given profile and region. The
// client's Profile is the profile the SDK resolved, so it names the profile
// in use even when the flag was empty and AWS_PROFILE chose it.
func NewClient(ctx context.Context, profile, region string) (*Client, error) {
	c, cfg, err := configuredClient(ctx, profile, region)
	if err != nil {
		return nil, err
	}

	identity, err := c.STS.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		if needsSSOLogin(err) {
			// Log in to the source profile, then retry the original role.
			source := loadedProfile(cfg)
			for source.Source != nil {
				source = *source.Source
			}
			if source.SSOSessionName != "" || source.SSOStartURL != "" {
				return nil, &SSOLoginRequired{Profile: source.Profile, Err: err}
			}
		}
		return nil, fmt.Errorf("unable to get AWS account info: %w", err)
	}
	c.Account = aws.ToString(identity.Account)
	c.CallerARN = aws.ToString(identity.Arn)
	if credentials, retrieveErr := cfg.Credentials.Retrieve(ctx); retrieveErr == nil {
		c.CurrentAccessKeyID = credentials.AccessKeyID
	}

	return c, nil
}
