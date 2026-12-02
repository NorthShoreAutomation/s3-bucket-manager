# Restricted credentials: graceful denials and visible access

Date: 2026-12-02
Status: approved by requester; for maintainer review
Related: #89, #20

## Intent

s3m is used with restricted IAM keys, such as a bucket-scoped key that can list, read and write objects in one bucket but is denied `s3:ListAllMyBuckets`, `s3:GetBucketPolicy`, `s3:GetBucketLocation` and all IAM reads. Today many denials either block work that the key could do, discard data already loaded, misreport results, or show raw AWS errors (RequestID, HostID, account ID, caller ARN).

Goals:

1. Every AWS permission denial degrades gracefully. Denied reads become "unknown", denied writes give one plain line naming the action, and nothing discards data already loaded or reports a false result.
2. The TUI shows what the current credentials are known to be able to do, per session.

Non-goals:

- Predicting permissions in advance. Restricted keys are usually also denied `iam:SimulatePrincipalPolicy`, and writes cannot be probed safely.
- Changing what s3m does with full-permission credentials.

Anti-goals:

- Hiding or hard-disabling actions based on an observation. Grants can be scoped to a prefix or a condition, so one denial is evidence, not proof.
- Weakening any existing safety guard (the `policyKnown` edit guard, overwrite consent, partial-creation recovery).

## Approaches considered

1. **Reactive only.** Plain error messages and "Unknown" labels, with no record of capabilities. Smallest, but gives the user no overview.
2. **Passive record, annotate, never block (chosen).** A per-session record of allowed, denied and untried actions. Reads are recorded from calls s3m already makes when a bucket opens. Writes are recorded on their first success or failure. Denied actions are annotated but remain usable.
3. **Hard gating or write probes.** Hide or disable denied actions. Rejected: wrong for prefix-scoped policies, goes stale, and writes cannot be probed safely.

## Design

### Error classification (`internal/aws/errors.go`)

```go
type Kind int // KindDenied, KindCredentials, KindWrongRegion, KindThrottled, KindPrecondition, KindOther
type Failure struct {
    Kind                              Kind
    Service, Op, Action, Resource, Reason string
    Err                               error
}
func (f *Failure) Unwrap() error
func Explain(err error) *Failure // nil for nil
```

- `Op` comes from `*smithy.OperationError`. The code comes from `smithy.APIError`.
- Denied means `AccessDenied`, `AccessDeniedException`, or bare `Forbidden`. A 403 on HEAD has no body, so the SDK derives the code `Forbidden` from the status text (`s3shared/xml_utils.go`). The current `isAccessDenied` misses it.
- Some 403s are not permission denials:
  - `InvalidAccessKeyId`, `SignatureDoesNotMatch`, `ExpiredToken`, `InvalidClientTokenId`, `RequestTimeTooSkewed` → `KindCredentials`.
  - `InvalidObjectState` (archived object) → `KindOther`.
  - `PermanentRedirect`, `MovedPermanently`, 301 → `KindWrongRegion`.
  - `SlowDown`, `Throttling`, `ThrottlingException`, `TooManyRequestsException`, `RequestLimitExceeded`, and the retryer's "exceeded maximum number of attempts" → `KindThrottled`.
  - `PreconditionFailed` (412) and `ConditionalRequestConflict` (409) → `KindPrecondition`.
- `Action` is parsed from the message (`is not authorized to perform: (\S+)`, which covers KMS actions like `kms:Decrypt`). Otherwise it falls back to an operation-to-IAM-action table.
- `Reason` comes from the message suffix: explicit deny, service control policy, permissions boundary, or Block Public Access.
- `DeleteObjects` per-key errors carry their `Code`. Build a `Failure` from `Errors[i].Code` rather than flattening to a string.
- `ErrIAMAccessDenied` stays as a sentinel. A denied `Failure` from IAM `ListUsers` must still satisfy `errors.Is(err, ErrIAMAccessDenied)`, so the PR #20 tests keep passing.
- `Message(err) string` returns one plain line under about 76 columns, with no IDs or ARNs:
  - Denied: `<Verb> not permitted: these credentials lack <action>.`
  - Credentials: `AWS credentials are invalid or expired. Renew them and press r.`
  - Region: `Bucket is in another region; reopen with --region <region>.`
  - Throttled: `AWS is throttling requests. Wait and press r.`
  - Other: a short form of the AWS message.

### Bug fixes (each independent of the presentation work)

- **#89, bucket policy unreadable.** `readBucketPolicy` returns a typed `ErrPolicyUnreadable` on denial.
  - `GetPrefixAccessStatus` returns prefixes with unknown state.
  - The TUI keeps the prefix list with `policyKnown=false`.
  - Folder delete proceeds.
  - Post-delete grant cleanup becomes a warning, not a failure.
  - `m.prefixes` is reset on bucket open and leave, so a failed load never shows another bucket's prefixes.
  - CLI `access show` prints "unknown" for each prefix.
  - Mutations (`access set`) still refuse when the policy is unreadable.
- **Public-access rollback.** `SetPrefixPublic` loosens the public access block, then writes the policy. If the policy write fails, restore the previous block settings and report both outcomes.
- **EmptyBucket.** Check `DeleteObjectsOutput.Errors`, as `DeleteObjectKeys` and `DeletePrefix` already do. Progress counts only deleted objects. The `DeleteBucket` `BucketNotEmpty` retry sleep respects ctx.
- **Upload pre-check.** When `ObjectWriteCondition`'s `HeadObject` is denied (`Forbidden`), return a typed "unverifiable" result rather than a fatal error. A key without `s3:ListBucket` also gets 403 rather than 404 for a new object. The upload review then offers an explicit "upload without overwrite check" choice (no silent overwrite). Apply the same to URL upload and `http-copy`.
- **IAM partial reads.**
  - A `ListUserTags` denial becomes one summarised error, not one per user.
  - Concurrency in `ListManagedUsers` is bounded.
  - `DeleteManagedUser` stops at the first denied step, names it, and never leaves a half-deleted user silently.
  - `ListBucketUsers` keeps the cause rather than "failed to fetch access for N user(s)".
- **CLI.**
  - Errors print once, without usage: `SilenceUsage`/`SilenceErrors`, and `main` prints `Message(err)`.
  - A `--debug` flag prints the raw error.
  - `bucket delete` and `http-copy` resolve the region with `GetBucketRegion`.
  - The create-bucket "name may already be taken" hint appears only for `BucketAlreadyExists`/`BucketAlreadyOwnedByYou`.
  - A denied `ListBuckets` hints `--bucket <name>`.

### TUI presentation

- **Plain error lines.** Every raw surface (`statusText`, `bucketUsersError`, transfer review, share, URL upload, users messages) shows `Message(err)`. `e` opens the full raw error in the existing `inspectText` dialog.
  - Errors are tracked per kind, so the policy error no longer sticks on every tab.
  - The user picker renders its load error.
  - A failed listing shows the error, not "This folder is empty" or "No buckets found".
  - The bucket list's denied state suggests `--bucket`.
- **Session access record.** One `*sessionAccess` on `App`, shared by pointer with sub-models and written only in `Update`, like the existing request counters.
  - Key: `{bucket, iamAction}`, where an empty bucket means account-level. Entry: `{state: untried|allowed|denied, reason, at}`.
  - Populated from read results at bucket open:
    - `ListContents` → `s3:ListBucket`
    - `GetBucketPolicy` → `s3:GetBucketPolicy`
    - `ListUsers` → `iam:ListUsers`
    - `GetPublicAccessBlock` → `s3:GetBucketPublicAccessBlock`
    - CloudWatch → `cloudwatch:GetMetricStatistics`
    - `ListBuckets` → `s3:ListAllMyBuckets`
  - `loadDirectBucketMetadata` must return the errors it currently discards.
  - Writes are recorded on success and failure. `r` re-probes reads.
- **Showing it.**
  - Header shows `Access: limited` once any read is denied.
  - Details gets a "Your access" section listing actions as allowed, not permitted, or not tried yet, with the note "Observed this session; untried actions are learned on first use".
  - Access tab: when the policy is unreadable, grant rows read "Unknown" and the edit hint is dropped. When IAM is denied, the add and remove user hints are dropped.
  - Footers are generated from a small action table (`key, label, iamActions, tab`). Denied actions are dimmed and annotated but still pressable.
  - `m` opens a real Actions panel for the current screen with each action's state. `?` stays as help.
  - Share warns when `s3:GetObject` is recorded as denied for the bucket.

Mockups (restricted key, 80 columns):

```
s3m  Account: 123456789012  Profile: uploader  Region: us-east-1  Access: limited
acme-drop  [Files]  Access  Details
Delete not permitted: these credentials lack s3:DeleteObject.  e: Details
Enter: Open  /: Filter  Space: Select  m: Actions  i: Full path  Tab: Access
```

```
Actions                                   (m)
  p  Upload local file        allowed
  U  Upload from URL          not tried yet
  g  Download                 allowed
  s  Temporary download link  allowed (uses s3:GetObject)
  n  New folder               not tried yet
  d  Delete                   not permitted (s3:DeleteObject, 14:02)
```

```
acme-drop  Files  Access  [Details]
Region: us-west-2
Created: Unknown (s3:ListAllMyBuckets not permitted)
Daily CloudWatch statistics: Unknown (cloudwatch:GetMetricStatistics not permitted)
Your access with these credentials
  List files       allowed          Read bucket policy   not permitted
  Download         not tried yet    Public settings      not permitted
  Upload           allowed          Managed users        not permitted
  Delete           not permitted    Change public access not tried yet
Observed this session; untried actions are learned on first use.
```

## Testing

- No live AWS in tests.
- aws layer: reuse the embed-and-override mocks (`mockS3` in `internal/aws/s3_test.go`, `policySafeS3` in `policy_safety_test.go`, `accessDeniedAPIError` in `iam_test.go`), with `&smithy.GenericAPIError{Code: ...}` wrapped in `&smithy.OperationError{...}`.
- TUI: stubs embedding `awsClient.S3API`, driven through `app.Update` (`folder_count_test.go`, `tui_async_test.go`). Screen-fit checks use `assertFixtureBounds` (`screen_fixtures_test.go`).
- Every fix gets a regression test. Existing safety tests (`policy_safety_test.go`, `iam_safety_test.go`, `transfer_safety_test.go`) must stay green unchanged, unless a test asserted the old buggy behaviour; then the PR says so explicitly.

## Delivery

Stacked PRs, merged in order. Each merge to `main` triggers auto-release; merging the stack in one sitting collapses into one release, because the release workflow cancels in-progress runs.

| PR | Title | Base |
|---|---|---|
| A | `feat(aws): classify AWS failures` (plus this doc) | main |
| B | `fix: keep working when the bucket policy is unreadable` (#89, plus public-access rollback) | A |
| C | `fix(aws): surface per-object failures when emptying a bucket` | main |
| D | `fix(tui): allow uploads when the destination cannot be checked` | A |
| E | `fix(aws): summarise IAM partial-read denials and stop unsafe user deletes` | B |
| F | `fix(cmd): print plain CLI errors once` | E |
| G | `feat(tui): plain error lines with a details view` | F |
| H | `feat(tui): session access record and capability-aware actions` (plus CHANGELOG for all) | G |

C and D do not edit `CHANGELOG.md`; H adds entries for every PR.

## Appendix: audit (2026-12-02, at v0.8.0 `90ece0c`)

The full call-by-call inventory, other failure modes and the error-surface map follow. Line numbers refer to `90ece0c`.

Severity: **B** blocks work, **L** loses or misreports data, **U** raw or ugly message, **OK** fine. "Raw" means the wrapped SDK error with StatusCode, RequestID, HostID and caller ARN.

### S3 and CloudWatch reads

| Call (file:line, func) | IAM action | aws-layer denial handling | TUI | CLI | Sev |
|---|---|---|---|---|---|
| `ListBuckets` `s3.go:29-35` | `s3:ListAllMyBuckets` | wrapped raw | `buckets.go:211-213`: one truncated raw line plus "No buckets found" (`browser_view.go:69,76`), no `--bucket` hint. Users bucket picker `users.go:218` → raw (`:410`). Direct mode ignores it (`buckets.go:1463`) → Created "Unknown" | `cmd/bucket.go:32-34` "Could not list buckets: could not list buckets: …". `bucket delete` ignores the error (`:133`) and uses the default region | B/U |
| `HeadBucket` via `manager.GetBucketRegion` `s3.go:426` | none (anonymous) | falls back to `GetBucketLocation` | `app.go:422-425` silently falls back to the client region | `cmd/access.go:32,104` raw | OK |
| `GetBucketLocation` `s3.go:433` | `s3:GetBucketLocation` | swallowed | — | — | OK |
| `GetPublicAccessBlock` `metadata.go:17` | `s3:GetBucketPublicAccessBlock` | `known=false` plus err | err dropped (`s3.go:63`, `buckets.go:1481`) → "Unknown" (`browser_view.go:246`), no reason | "unknown" plus `MetadataError` (`cmd/bucket.go:39-47`) | OK |
| `GetMetricStatistics` `s3.go:387` | `cloudwatch:GetMetricStatistics` | `Known=false` plus err | "Unknown"; denied and no-samples look the same | — | OK |
| `ListObjectsV2` `ListContents` `s3.go:517` | `s3:ListBucket` | raw | `buckets.go:1614-1616`: truncated raw plus "This folder is empty" | — | B/U |
| `ListObjectsV2` `ListPrefixes` `s3.go:456` | `s3:ListBucket` | raw | `buckets.go:1434-1436`, sticky error | `cmd/access.go:37` raw | U |
| `ListObjectsV2` `CountObjects` `s3.go:208`, `DeletePrefix` `:235`, `IsBucketEmpty` `:341` | `s3:ListBucket` | raw | folder-count error `buckets.go:1797-1799` | `cmd/bucket.go:142` | U |
| `GetBucketPolicy` `readBucketPolicy` `s3.go:759-766` | `s3:GetBucketPolicy` | only `NoSuchBucketPolicy` handled | `loadPrefixes` `buckets.go:1438-1441` drops the fetched prefix list. Folder delete blocked (`:1801-1804`). Selection delete with folders reports failure after deleting (`:1959-1973`). Edit guard works (`:1272-1275`) | `access show` fails (`cmd/access.go:47-49`). `access set` correctly fails (pinned by `policy_safety_test.go:36`) | **B/L** |
| `HeadObject` `ObjectWriteCondition` `transfer_safety.go:19` | `s3:GetObject` (plus `s3:ListBucket` for 404) | 403 `Forbidden` → raw | upload and URL upload blocked (`transfer.go:121` refuses Enter while `err != nil`; `urlupload.go:277-280`) | not used by `http-copy` | **B** |
| `HeadObject` `GetObjectSize` `s3.go:649` | `s3:GetObject` | raw | ignored, size unknown (`transfer.go:167-170`) | — | OK |
| `GetObject` `DownloadFile` `s3.go:631` | `s3:GetObject`, plus `kms:Decrypt` on SSE-KMS | raw | `transfer.go:174-177`: review dialog reopens with raw error (`:197-198`); temp file removed | — | U |
| `PresignGetObject` `presign.go:158` | none at signing time | local only | link generated and copied with no check that the key can read the object (`share.go:364`) | — | L (silent) |
| `GetCallerIdentity` `client.go:118-120` | none | "unable to get AWS account info: raw" | TUI never starts | "Could not connect to AWS…" | U (expired creds) |

### S3 writes

| Call | IAM action | aws-layer | TUI | CLI | Sev |
|---|---|---|---|---|---|
| `PutObject` `CreatePrefix` `s3.go:479` | `s3:PutObject` | raw | `buckets.go:1383-1385` returns to the name dialog with raw | — | U |
| Upload `uploadStream` `s3.go:711-750` (`PutObject` or multipart, conditional) | `s3:PutObject`; `kms:GenerateDataKey` on SSE-KMS | raw; 412/409 conditional failures raw | `transfer.go:162-164` → review dialog with raw | `cmd/http_copy.go:238-250` raw; region is the `--region` flag only, so cross-region gives 301 | U |
| `AbortMultipartUpload` `s3.go:738` | `s3:AbortMultipartUpload` | appends a second raw error (`:745`) | two raw errors in one line | same | U |
| `DeleteObject` `s3.go:156` | `s3:DeleteObject` | raw | `buckets.go:1812-1814` | — | U |
| `DeleteObjects` `s3.go:180`, `:250` | `s3:DeleteObject` | per-key: `could not delete "k": Access Denied` (code lost; uses only `Errors[0].Message` at `:188`, `:258`) | bulk path "Delete stopped. N removed; …" (`buckets.go:402-416`) | — | OK/U |
| `ListObjectVersions` + `DeleteObjects` `EmptyBucket` `s3.go:285`, `:309` | `s3:ListBucketVersions`, `s3:DeleteObjectVersion` | list raw; **per-key errors ignored** | false progress, then `BucketNotEmpty` after about 20 s (`s3.go:131-143`, `time.Sleep` ignores ctx); "Bucket deletion stopped. Completed deletions remain." (`buckets.go:368-374`) | not used | **L** |
| `DeleteBucket` `s3.go:132` | `s3:DeleteBucket` | raw | as above | `cmd/bucket.go:160` raw | U |
| `CreateBucket` `s3.go:101` | `s3:CreateBucket` | raw | stays in dialog with raw (`buckets.go:898-900`) | `cmd/bucket.go:99` "The name may already be taken. Try: name-account" (wrong for a denial) | U |
| `PutPublicAccessBlock` after create `s3.go:107-117` | `s3:PutBucketPublicAccessBlock` | `PartialBucketCreationError` (`creation.go`) | "The bucket exists. Inspect Access before retrying." (`browser_view.go:41-43`) | same misleading wrapper | OK |
| `SetPrefixPublic` `s3.go:897`, `:901` | `s3:PutBucketPublicAccessBlock`, `s3:PutBucketPolicy` | **if the policy write is denied, block settings stay loosened, no rollback** (`:903`) | raw via `buckets.go:1299` | `cmd/access.go:126` | **L** (security posture) |
| `SetPrefixesPrivate` `s3.go:939`, `:943`, `:953` | `s3:DeleteBucketPolicy`, `s3:PutBucketPolicy`, `s3:PutBucketPublicAccessBlock` | partial messages plus raw | raw | `cmd/access.go:135` | U |

### IAM

| Call | IAM action | aws-layer | TUI | CLI | Sev |
|---|---|---|---|---|---|
| `ListUsers` `iam.go:48-53` | `iam:ListUsers` | `ErrIAMAccessDenied` | Access tab friendly (`buckets.go:591-592`); Users screen "Could not load users: IAM access denied…" (`users.go:378-380`); picker hides it (`buckets.go:1564-1581` never renders `statusText()`) | `cmd/user.go:34-41` plain | OK |
| `ListUserTags` `iam.go:81-85`, `:119` | `iam:ListUserTags` | one error per user, newline-joined, unbounded goroutines | `bucketUsersError = err.Error()` (`buckets.go:594`) rendered unwrapped (`browser_view.go:276`); N raw lines push rows off screen | N raw lines | **U** |
| `ListAccessKeys` `iam.go:528`, `:89` | `iam:ListAccessKeys` | key count unknown plus error | "Partial user list: raw" | "Warning: user metadata is incomplete" (`cmd/user.go:44`) | U |
| `GetUserPolicy` `iam.go:274-284` | `iam:GetUserPolicy` | raw; in `ListBucketUsers` collapsed to "failed to fetch access for N user(s)" (`:440`) | cause lost; user detail raw (`users.go:395`) | — | U |
| `PutUserPolicy`/`DeleteUserPolicy` `iam.go:356`, `:375` | `iam:PutUserPolicy`, `iam:DeleteUserPolicy` | raw | `buckets.go:1206-1207`, `1245-1247`; `users.go:846` | — | U |
| `CreateManagedUser` `iam.go:152-193` | `iam:CreateUser`, `TagUser`, `PutUserPolicy`, `CreateAccessKey` | `PartialUserCreationError` embeds raw | "Creation stopped after creating the user… Do not repeat Create." (`users.go:1125`) | `cmd/user.go:107-110` | OK/U |
| `DeleteManagedUser` `iam.go:446-480` | `iam:ListUserPolicies`, `DeleteUserPolicy`, `ListAccessKeys`, `DeleteAccessKey`, `DeleteUser` | **all but `DeleteUser` swallowed**; the real denial is hidden behind `DeleteConflict`, and policies may be removed while keys and the user survive | raw (`users.go:505`) | `cmd/user.go:185` | **L** |
| `RotateAccessKey` `iam.go:485-497` | `iam:ListAccessKeys`, `iam:CreateAccessKey` | a list denial blocks creation | raw (`users.go:445-448`) | `cmd/user.go:210` | U |
| `DeleteAccessKey` `iam.go:513`, `UpdateAccessKey` `:566` | `iam:DeleteAccessKey`, `iam:UpdateAccessKey` | raw | `users.go:951-955` → `:491` | — | U |

### Other permission-adjacent failure modes

- **Region and 301**: raw `PermanentRedirect` (or `MovedPermanently` on HEAD). Reachable three ways: `bucket delete` (`cmd/bucket.go:131-138`), `http-copy` (`cmd/http_copy.go:242`), and the silent fallback in `NewAppForBucket` (`app.go:422-425`).
- **KMS**: listing works, then download or upload fails with `AccessDenied` naming `kms:Decrypt` or `kms:GenerateDataKey`. Take the action from the message, not the operation.
- **Archived objects**: `GetObject` returns 403 `InvalidObjectState`; must not be labelled a permission problem.
- **Account-level Block Public Access**: `PutBucketPolicy` returns `AccessDenied` even with full IAM rights; the message suffix says so.
- **SCP, explicit deny, permissions boundary**: the message suffix distinguishes them. Cross-account denials give only "Access Denied".
- **Expired or invalid credentials**:
  - At startup: raw `ExpiredToken` / `InvalidClientTokenId`, printed twice plus usage (no `SilenceUsage`/`SilenceErrors` in `cmd/root.go`; `main.go:11-12` prints again).
  - Mid-session: raw on every action, `BadRequest` on HEAD.
  - SSO refresh failures are not `smithy.APIError`.
- **Throttling**: `ListManagedUsers` starts one goroutine per IAM user (`iam.go:76-101`), giving a raw "exceeded maximum number of attempts".
- **Conditional writes**: 412 `PreconditionFailed` and 409 `ConditionalRequestConflict` are raw.

### How errors reach the screen (TUI)

- **Message**: `bucketErrorMsg{err, kind, bucket, prefix, request}` (`status.go:7-11`). `matchesError` (`:33-48`) drops stale ones.
- **Handler** (`buckets.go:352-381`): sets `m.err` and `m.errKind`, applies per-kind side effects, then re-dispatches as `errMsg` (`:382-418`), which clears loading flags.
- **Single error slot**: one `m.err`; later errors overwrite earlier ones. `clearError(kind)` clears only when `errKind` is empty or equal, so the `prefixes` error is sticky across tabs (`status.go:15-20`, `buckets.go:522`).
- **Rendering**: `statusText()` (`browser_view.go:8-19`) prints `"Error: " + err.Error() + ". Retry or Escape to return."` verbatim. The Files view and bucket list truncate to one line (`:69`, `:189`) and then print "This folder is empty…" / "No buckets found…" even on error (`:69-76`, `:188-201`).
- **Other raw surfaces**: `bucketUsersError` (`buckets.go:594`), `transferReview.err` (`transfer.go:197`), `share.errText` (`share.go:98,125,379`), `urlUpload.inputError` (`urlupload.go:185,299`), `usersModel.message` / `detailMessage` (`users.go:378-505`).
- **Stale prefixes**: `m.prefixes` is not reset on bucket open (`buckets.go:848-871`) or leave (`:1105-1121`).
- **Dead code**: `App.err` (`app.go:147-151`, `:236-238`) is never set.
- **Key hints**: footers are string literals: `browser_view.go:94` (list), `:175` (Details), `:233-236` (Files), `:286` (Access), and `users.go:1182`, `:1208`, `:1296`. `m` and `?` open one static help text (`app.go:115-118`, `:242-254`). Global keys are at `app.go:111-130`. The `inspectText` dialog is at `buckets.go:276-287` / `browser_view.go:109-111`.
