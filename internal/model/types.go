package model

import "time"

type Bucket struct {
	Name         string
	Region       string
	CreationDate time.Time
	IsPublic     bool
	AccessKnown  bool
	ObjectCount  int64
}

type PermissionLevel string

const (
	PermRead            PermissionLevel = "read"
	PermReadWrite       PermissionLevel = "read-write"
	PermReadWriteDelete PermissionLevel = "read-write-delete"
)

type BucketAccess struct {
	Bucket     string
	Permission PermissionLevel
}

type UserPermission struct {
	Username   string
	Permission PermissionLevel
}

type User struct {
	Name          string
	ARN           string
	CreateDate    time.Time
	BucketAccess  []BucketAccess
	KeyCount      int
	KeyCountKnown bool
}

type AccessKey struct {
	AccessKeyID     string
	SecretAccessKey string
	UserName        string
	CreateDate      time.Time
	Status          string
}

// PrefixAccess reports whether a prefix has an s3m-managed public grant.
// Known is false when the bucket policy could not be read; IsPublic is then
// false but means nothing.
type PrefixAccess struct {
	Prefix   string
	IsPublic bool
	Known    bool
	// Customised means the folder's s3m statement is public but was changed
	// outside s3m, so it is no longer the exact grant s3m writes.
	Customised bool
}
