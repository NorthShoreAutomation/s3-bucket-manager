package tui

import (
	"context"
	"errors"
	"sync"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/smithy-go"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// fakeIAM is an IAM admin's view: every listed user is managed by s3m.
// Calls it does not implement panic through the nil embedded interface.
type fakeIAM struct {
	awsClient.IAMAPI
	users   []string                     // ListUsers
	policy  string                       // every user's s3m policy; "" is NoSuchEntity
	keys    []iamtypes.AccessKeyMetadata // ListAccessKeys
	putErr  error                        // PutUserPolicy fails with it
	putFunc func(context.Context) error  // or, when set, with what it returns
	putUser func(user string) error      // or, when set, with what it returns for the user

	mu               sync.Mutex
	puts             []string // users PutUserPolicy was called for
	created, deleted int      // CreateAccessKey and DeleteAccessKey calls
}

func (f *fakeIAM) ListUsers(context.Context, *iam.ListUsersInput, ...func(*iam.Options)) (*iam.ListUsersOutput, error) {
	out := &iam.ListUsersOutput{}
	for _, name := range f.users {
		out.Users = append(out.Users, iamtypes.User{UserName: sdkaws.String(name)})
	}
	return out, nil
}

func (f *fakeIAM) ListUserTags(context.Context, *iam.ListUserTagsInput, ...func(*iam.Options)) (*iam.ListUserTagsOutput, error) {
	return &iam.ListUserTagsOutput{Tags: []iamtypes.Tag{{Key: sdkaws.String("s3m:managed"), Value: sdkaws.String("true")}}}, nil
}

func (f *fakeIAM) GetUserPolicy(context.Context, *iam.GetUserPolicyInput, ...func(*iam.Options)) (*iam.GetUserPolicyOutput, error) {
	if f.policy == "" {
		return nil, &smithy.GenericAPIError{Code: "NoSuchEntity", Message: "none"}
	}
	return &iam.GetUserPolicyOutput{PolicyDocument: sdkaws.String(f.policy)}, nil
}

func (f *fakeIAM) PutUserPolicy(ctx context.Context, in *iam.PutUserPolicyInput, _ ...func(*iam.Options)) (*iam.PutUserPolicyOutput, error) {
	f.mu.Lock()
	f.puts = append(f.puts, sdkaws.ToString(in.UserName))
	f.mu.Unlock()
	if f.putUser != nil {
		if err := f.putUser(sdkaws.ToString(in.UserName)); err != nil {
			return nil, err
		}
		return &iam.PutUserPolicyOutput{}, nil
	}
	if f.putFunc != nil {
		return nil, f.putFunc(ctx)
	}
	if f.putErr != nil {
		return nil, f.putErr
	}
	return &iam.PutUserPolicyOutput{}, nil
}

func (f *fakeIAM) CreateUser(_ context.Context, in *iam.CreateUserInput, _ ...func(*iam.Options)) (*iam.CreateUserOutput, error) {
	return &iam.CreateUserOutput{User: &iamtypes.User{UserName: in.UserName}}, nil
}

func (f *fakeIAM) TagUser(context.Context, *iam.TagUserInput, ...func(*iam.Options)) (*iam.TagUserOutput, error) {
	return &iam.TagUserOutput{}, nil
}

func (f *fakeIAM) ListAccessKeys(context.Context, *iam.ListAccessKeysInput, ...func(*iam.Options)) (*iam.ListAccessKeysOutput, error) {
	return &iam.ListAccessKeysOutput{AccessKeyMetadata: f.keys}, nil
}

// CreateAccessKey fails: no test expects a key to be created.
func (f *fakeIAM) CreateAccessKey(context.Context, *iam.CreateAccessKeyInput, ...func(*iam.Options)) (*iam.CreateAccessKeyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created++
	return nil, errors.New("unexpected key creation")
}

func (f *fakeIAM) DeleteAccessKey(context.Context, *iam.DeleteAccessKeyInput, ...func(*iam.Options)) (*iam.DeleteAccessKeyOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted++
	return &iam.DeleteAccessKeyOutput{}, nil
}

// putUsers is who PutUserPolicy was called for, in order.
func (f *fakeIAM) putUsers() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.puts...)
}

func (f *fakeIAM) counts() (created, deleted int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.created, f.deleted
}
