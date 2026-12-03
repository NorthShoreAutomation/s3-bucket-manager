# Restricted credentials: graceful denials and visible access

Date: 2026-12-02
Status: approved by requester; for maintainer review. Revised 2026-12-02: capability sources, commands menu, responsive tables.
Related: #89, #20

## Intent

s3m is used with restricted IAM keys, such as a bucket-scoped key that can list, read and write objects in one bucket but is denied `s3:ListAllMyBuckets`, `s3:GetBucketPolicy`, `s3:GetBucketLocation` and all IAM reads. Today many denials either block work that the key could do, discard data already loaded, misreport results, or show raw AWS errors (RequestID, HostID, account ID, caller ARN).

Goals:

1. Every AWS permission denial degrades gracefully. Denied reads become "unknown", denied writes give one plain line naming the action, and nothing discards data already loaded or reports a false result.
2. Every screen makes it easy to see the full extent of what the current credentials can do there. The footer shows the available actions; a per-screen Commands menu (`m`) lists everything, including what isn't permitted and why.
3. Tables use the whole terminal and resize with it.

Non-goals:

- General IAM policy evaluation. Restricted keys are usually denied `iam:SimulatePrincipalPolicy` and IAM reads. s3m uses its own managed policy where it can read it, side-effect-free probes, deductions, and observation instead.
- Changing what s3m does with full-permission credentials.

Anti-goals:

- Making an action impossible to find. A known-denied action leaves the footer but always stays listed, greyed out with its reason, in the Commands menu. Grants can be scoped to a prefix or a condition, so capability is tracked per folder and re-checked on `r`.
- Any probe that writes, overwrites or leaves a delete marker.
- Weakening any existing safety guard (the `policyKnown` edit guard, overwrite consent, partial-creation recovery).

## Approaches considered

1. **Reactive only.** Plain error messages and "Unknown" labels, with no record of capabilities. Smallest, but gives the user no overview.
2. **Capability record from several sources, shown on every screen (chosen).** A per-session record of allowed, denied and unknown actions, fed by the key's own s3m policy (managed keys), side-effect-free probes when a folder opens, deductions, and observed results. Footers show what's available; a Commands menu shows everything with reasons.
3. **IAM policy simulation.** Ask IAM what is allowed (`SimulatePrincipalPolicy`). Rejected: restricted keys are denied it, and it ignores bucket policies in practice.

The first draft chose "annotate, never block" with no write probes. Live tests on 2026-12-02 showed conditional requests give side-effect-free write and delete probes, and the requester chose to hide known-denied actions from footers while keeping them listed in the Commands menu.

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

- **Plain error lines.** Every raw surface (`statusText`, `bucketUsersError`, transfer review, share, URL upload, users messages) shows `Message(err)`. `!` (or `ctrl+o`, which also works while a text field has focus and `!` is typed) opens the error details: a centred overlay, red (amber for throttling and preconditions), with WHAT HAPPENED, WHY, WHAT YOU CAN DO (per kind, naming keys, never CLI flags), TECHNICAL (service, operation, action, resource, code and HTTP status, request and host IDs; empty rows left out) and FULL MESSAGE. It scrolls, and `c` copies a plain-text version for a ticket. Identifiers appear only there. `e` only ever edits; `E` is not bound.
  - Errors are tracked per kind, so the policy error no longer sticks on every tab.
  - The user picker renders its load error.
  - A failed listing shows the error, not "This folder is empty" or "No buckets found".
  - The bucket list's denied state suggests opening a bucket by name with `o`. No TUI screen suggests CLI flags (`--bucket`, `s3m …`); the CLI's own hints are unchanged.
- **Permission notices: the one exception to "no boxes inside boxes".** A denial is drawn as a small rounded box in the error colour, titled in its border (`╭─┤ Not permitted ├──╮`), wrapped (never truncated) to the width of the section it sits in, with one column of padding. Line 1 says what can't be done (`errorLine`/`Message`), line 2 the IAM action or reason (`Failure.Action`/`Reason`), and an optional line 3 what it means for the user. Placement:
  - Where content is missing because of a denial, the notice replaces that content: the Files table (with "Press r to retry" under it), the bucket list (with an accent "Open a bucket" call-to-action box under it: `Press  o  to open a bucket by name`, a dim generic example, and `Press  p  to switch profile` when another profile exists), the Users list, Access's MANAGED USERS body, a notice at the top of Access's PUBLIC ACCESS (rows still show `○ Unknown`), and Details' STORAGE body. Created gets a small notice only when it is the only missing field.
  - An action that just failed with a denial puts the notice just above the bottom border, in place of the status line. It clears on the next key (not the details key). A notice whose error has details shows `! details` in its own bottom border (the key bold red); a notice with no underlying error has a plain border. Non-denial errors stay one red status line, ending in a dim `! details`.
  - Dialogs (share, upload review, open by name, profile switch, confirmations) show their denial inside the dialog; the screen behind does not repeat it.
  - A failure is reported in one place only.
- **Partial-state failures open a modal popup.** A partial user creation or deletion, a partial bucket creation, a folder or selection delete that stopped after removing objects, a bucket deletion that stopped after emptying some of it, a public-access change whose rollback failed (settings left loosened), and credentials rejected after the session has already worked. The popup is centred with a red border and a title such as "Deletion stopped partway"; its body says what was done, what wasn't, and what to do next; its hints are `Enter ok · ! details`. Other keys are ignored until it is dismissed, and the error is not also shown as a status line or notice. After dismissal the screen refreshes as before.
- **Session access record** (`internal/tui/access.go`). One `*sessionAccess` on `App`, shared by pointer with sub-models and written only in `Update`, like the existing request counters.
  - Key: `{bucket, prefix, capability}`. An empty bucket means account-level; an empty prefix means bucket-wide.
  - Entry: `{state: unknown|allowed|denied, source: policy|probe|deduced|observed, reason, at}`.
  - Capabilities, user-facing, each mapped to the IAM actions it needs:
    - Bucket: List files, Download, Share link, Upload, New folder, Delete, Read public settings, Change public access.
    - Account: List buckets, Create bucket, Delete bucket, Manage users, Manage keys.
  - Lookups fall back from the exact prefix, to the bucket, to unknown.

- **Where capability knowledge comes from**, in order of precedence. Later sources never override an earlier source's result.
  1. **Own policy (managed keys).**
     - s3m-managed users get one extra statement in the inline policy s3m writes:
       `{"Sid":"s3mSelfRead","Effect":"Allow","Action":["iam:GetUserPolicy"],"Resource":"arn:<partition>:iam::*:user/${aws:username}"}`
       The `${aws:username}` placeholder needs the `"Version":"2012-10-17"` policy. Verify `buildBucketPolicyWithPermissions` emits it. The partition (`aws`, `aws-us-gov`, `aws-cn`) comes from the caller ARN, as for the S3 ARNs. `iam:GetUserPolicy` cannot be limited to one policy name, so the key can read all of its own inline policies, not only `s3m-bucket-access`; it cannot list their names, read its user record or read anything about another user. Policies written with the earlier, wider statement (`iam:GetUser`, `iam:ListUserPolicies` too) also let the key list its own inline policies and read its own tags and permissions boundary; they are still recognised and are narrowed on refresh.
       IAM caps a user's inline policies at 2,048 characters in total, whitespace not counted. When the policy with the statement would be over that, s3m writes it without the statement. The limit also counts the user's other inline policies, which s3m does not measure, so when IAM refuses a document that carried the statement with `LimitExceeded`, s3m sends it once more without the statement. In both cases, if the write without the statement succeeds, the access is saved, s3m says "self-read was left out", and that key falls back to sources 2 to 4 like any key without an s3m policy. If that one retry also fails, nothing is saved and its error is returned; s3m does not retry again.
     - At startup, s3m resolves its own user name from `GetCallerIdentity` (an `:user/<name>` ARN only; skip roles and federated users), reads `s3m-bucket-access`, and maps its statements back to permission levels. Parsing is strict: a statement counts only if it is exactly what s3m writes (Allow, Sid `s3m<N>`, one level's exact action set, the bucket and `bucket/*` ARNs, nothing else). Any other statement makes the policy customised: s3m shows the s3m grants with "customised policy — edit in IAM", makes no claims from it, and never rewrites it.
     - This is authoritative for allowed actions only. A bucket policy, SCP or permissions boundary can still deny, so a later observed denial still wins for that action.
     - Existing managed users get the statement whenever their access is next applied. The Users screen offers "Refresh s3m policies" (`R`), which re-applies every managed user's current access unchanged. It goes through the normal review and confirm flow.
  2. **Safe probes and eager checks.** s3m checks before the user tries, in the background: opening a bucket checks its root; resting on a folder in Files for about 300 ms checks that folder (its listing with `MaxKeys` 50 and URL encoding, then the probes below); the bucket list checks list access for each bucket with one `ListObjectsV2` (`MaxKeys=1`, `EncodingType=url`). At most 4 checks run at once, each `{bucket, prefix, capability}` at most once per session; `r` checks again. Checks are off with `--no-probe`, a custom endpoint and after a probe anomaly; a profile switch cancels waiting checks and drops late answers. A pending check shows `checking…`; a check that can't run says why ("No file here to test — known after the first download", "Can't test without writing — known after first use"). A HEAD on a random missing key does not prove `GetObject` (verified 2026-12-02), so there is no such probe. Results are cached per `{bucket, prefix}` for the session and re-run on `r`. All were verified live on 2026-12-02 against versioned and unversioned buckets, with read-only, write-only and full keys; none wrote an object or a delete marker.
     - **List files:** the folder listing itself.
     - **Download and Share link:** `HeadObject` on the first listed file in the folder. 200 → allowed; 403/`Forbidden` → denied. With no file listed, the state stays unknown.
     - **Upload and New folder:** `PutObject` with `If-Match: "00000000000000000000000000000000"` (an impossible ETag), an empty body, on a random non-existent key under the current prefix (`.s3m-probe-<16 hex>`). `If-Match` never creates an object. `NoSuchKey`/404/412 → allowed; 403/`AccessDenied`/`Forbidden` → denied. Verified: a full key gets `NoSuchKey`; a read-only key gets AccessDenied.
       - A write-only key (`s3:PutObject` without `s3:GetObject`) also gets AccessDenied, because S3 needs read permission to evaluate `If-Match` (verified). So the upload probe runs only when Download is already known allowed for the folder (from the own policy, or from the Download probe, which is sent first). Otherwise Upload and New folder stay unknown and are learned on first use; real uploads send `If-None-Match: *`, which works for write-only keys.
       - It needs no listed file, so an empty folder probes Upload too when Download is known allowed.
       - Do not use `If-None-Match: *` on a listed key for this probe: if the object is deleted between the listing and the probe, S3 stores an empty object.
     - **Delete:** `DeleteObject` with `If-Match: "00000000000000000000000000000000"` on a random non-existent key under the current prefix (`.s3m-probe-<random>`). `NoSuchKey`/404/412 → allowed; 403 → denied. Verified to create no delete marker on a versioned bucket with a full key.
       - Unverified: a key with `s3:DeleteObject` but without `s3:GetObject`. If the response is AccessDenied there, it would be a false denial. Mitigation: if Download is denied, report Delete as unknown rather than denied.
     - Probes run only after the listing succeeds, at most one request per capability per folder. The bucket list sends only the list check, never an object probe.
     - A successful upload or delete probe means the server ignored `If-Match`. The result is unknown, s3m deletes what the probe may have stored (the probe object, by version if one is returned, or the delete marker), and probes stay off for the rest of the session.
     - Probes are off when a custom endpoint is configured (`AWS_ENDPOINT_URL`, `AWS_ENDPOINT_URL_S3`, `endpoint_url` in the profile, or an `s3` `endpoint_url` in the profile's `services` section; s3m reads the endpoint the built S3 client resolved) and with `--no-probe`.
  3. **Deduced.**
     - Bucket policy unreadable → Change public access denied, because s3m must read the policy before changing it.
     - `iam:ListUsers` denied → Manage users denied.
     - `s3:ListAllMyBuckets` denied → List buckets denied.
     - CloudWatch denied → statistics unavailable.
  4. **Observed.** Every action's success or classified denial (`Explain`) updates the record.

- **Bucket list without `s3:ListAllMyBuckets`** (requirement: launching `s3m` with no `--bucket` always shows your buckets).
  - When `ListBuckets` is denied, the bucket list is built from, in order, with duplicates merged:
    1. **Own policy:** buckets in the key's s3m policy (`OwnAccess`, PR E), each labelled with its level (`Read`, `Read + Write`, `Read + Write + Delete`).
    2. **Remembered buckets:** buckets successfully opened before with the same profile and account. s3m stores them in a small per-profile list (`$XDG_CONFIG_HOME/s3m/recent.json`, falling back to `~/.config/s3m/recent.json`; mode 0600; key = account ID + profile; at most 20 entries, most recent first). It records only bucket names and regions, never keys or credentials. A bucket that later fails to open with a denial or `NoSuchBucket` is dropped from the list.
    3. **Open by name:** `o: Open bucket by name` is always available on the bucket list, even when `ListBuckets` works. A bucket opened this way is remembered.
  - A one-line source note sits under the bucket-list title:
    - "From your s3m access policy"
    - "Buckets you've opened with this profile"
    - "This key can't list buckets. Press o to open one by name."
  - When none of the sources give a bucket, the screen shows that last note and the `o` action; it never shows a raw error.
  - `--bucket` keeps working as before and also records the bucket.
  - Region for policy-derived buckets: `GetBucketRegion` (HeadBucket) in the background, the same way `ListBuckets` resolves missing regions.
  - Existing managed keys need their policy refreshed once to gain self-read. Until then, sources 2 and 3 apply.

- **Showing it: every screen shows what you can do there.**
  - **Top bar:** `s3m` (bold accent, with a dim `dev` tag on development builds) on the left; the bucket is not repeated there, because the panel's `s3://` line shows it. On the right: the identity (bold, never truncated), then the access summary for the current scope, then the dim profile. Inside a bucket the summary describes this bucket: the level plus what is missing, e.g. `Read + Write (no delete)`, `Read (no upload)`. The s3m policy level is a minimum: once Upload or Delete is known allowed beyond it (another policy grants it), the summary is built from the checks instead, e.g. `Read + Write` for a Read bucket where an upload worked; green when everything granted works, blue for read-only, amber when something granted is denied or nothing is known allowed, `checking…` while checks run. Outside a bucket it describes the key: `12 buckets · admin`, `1 bucket · no admin`, or amber `can't list buckets`. The words carry the meaning without colour; the profile goes first when space runs short, then the summary.
  - **Dots:** green `●` allowed, red `●` not permitted (only), amber `◉ Public`, grey `○ Inactive`; pending is `checking…` text with no dot. The Commands panel ends with the legend `● allowed  ● not permitted  ◉ public  ○ inactive`, and the narrow Info panel adds `yes`/`no`/`?` by each dot.
  - **Location:** Files, Access and Details open with a padding row, the `s3://` path indented to the NAME column (`s3://` and separators dim, the last segment bold accent, no trailing slash, middle-truncated keeping the bucket and the last segments), and a blank row. Small heights drop the padding, then the blank row, never the path.
  - **Tables:** every column header is bold over a thin dim rule. Files rows have a fixed gutter: `▸ ` for the cursor, `✓ ` for a row marked with Space; marked rows are tinted, and the border says `N selected ─ x delete selected ─ Esc clear`.
  - **Info panel** shows only when there is something to describe: hidden while the bucket list is empty or denied and while a folder listing is denied.
  - **Profile dialog:** every profile is resolved in parallel when it opens (4 at a time, 5 s each, cached for the session, `r` checks again): identity, type (IAM user, role, SSO, process), region, whether it can list buckets, or a plain failure reason (SSO session expired, invalid key, needs MFA). Never the account ID. `credential_process` profiles (including profiles that chain to one through `source_profile`) are never checked in the background or on focus, because their command may prompt; they are checked only when you switch to them with Enter, and their row says "checks when you switch". Type and region come from the SDK's shared-config loading; s3m never reads key values.
  - **Confirmations, in three tiers, one rule:** what can't be undone needs the name typed exactly (file, folder, `delete N items` for a selection, bucket, IAM user, the access key's last 4 characters); what breaks access but is reversible needs `yes` in any case (deactivate key, remove a user's access, change an existing grant, make public or private, overwrite on upload or download); safe actions need a review and Enter (create, activate key, a new grant, upload with no overwrite). Refresh s3m policies stays `REFRESH`. Buttons name the action (`Enter: Delete`), with `Esc: Cancel`. The CLI's `user delete` and `bucket delete` ask for the name (`--yes` skips).
  - **Footer:** generated per screen from an action table (`key, label, capability, screens, priority`).
    - It shows actions that are allowed or unknown, in priority order, fitted to the terminal width.
    - Known-denied actions are left out of the footer.
    - `m: More` is always the last item whenever any action doesn't fit or is denied.
    - Files screen priority: `Enter: Open`, `g: Download`, `s: Share`, `p: Upload`, `/: Filter`, `Space: Select`, `d: Delete`, `n: New folder`, `U: Upload URL`, `i: Full path`, `Tab`.
  - **`m` opens a real "Commands" menu** for the current screen.
    - It lists every action that exists on this screen with its key and state:
      - available
      - checking… (a check is on its way) or unknown
      - not permitted (with the reason, e.g. `s3:DeleteObject`, or the policy level `Read only`, and where it was learned)
    - Unavailable rows are greyed out.
    - Choosing an available row runs it.
    - The menu is the single place that shows the full extent of what's possible on that screen.
    - `?` stays the general key help.
  - **Enter on a file** opens a small file panel with the file name, size and modified date, and the available file actions (Download, Share link, Delete, Full path), each with its key. Previously Enter on a file did nothing.
  - **Details tab:** "Your access" lists every bucket capability with its state and source, e.g. `Upload — allowed (policy: Read + Write)`, `Delete — not permitted (probe, 14:02)`. An unknown row says why it can't be checked yet, or `checking…`.
  - **Access tab:**
    - Unreadable policy → grant rows "Unknown", and the edit hint is removed.
    - IAM denied → the add and remove user hints are removed.
  - **Users screen** shows the same treatment for Create user, Manage keys and Delete user.
  - **Share** warns when Download is denied for the bucket.

- **Popups versus pages.** Places you navigate between are full pages: the bucket list, a bucket's Files, Access and Details, the users list, a user's access and their keys. Every task opened from one of them is a popup over it, and the page stays visible behind it.
  - **One frame** (`popupFrame` in `frame.go`) draws every popup, new and old: confirmations, open by name, create bucket, new folder, the permission choice, the profile switcher, the Commands panel, error details, the partial-failure popup, the file panel and the upload chooser.
    - Sizes: small (about 50 columns, as tall as its content), medium (about 72 columns, up to about 70% of the height) and large (about 80% by 80%). Each is clamped to the terminal with a one-cell margin, so the page's frame shows around it; at 60x12 every size grows to nearly fill the screen.
    - Title in the top border, with a step counter for a flow of several steps (`New user · 2/4`); key hints in the bottom border, btop style, as on panels. The border is accent for tasks, red for errors and failures, amber for warnings and the credentials.
    - The page behind is dimmed: its colours are removed and its text drawn faint. Only colour sequences are removed, so anything a page failed to clean still reaches the final sanitising.
    - A body taller than the popup scrolls (↑/↓, j/k, PgUp/PgDn) and keeps the cursor in view; the top border shows the position (`11–20 of 40`).
  - **Esc** always backs out one step. It never discards typed text without asking "Discard what you typed? y/N" (only `y` discards); a field that is empty closes at once. Typed confirmations (`yes`, a name) are not asked about.
  - **Errors inside a popup:** a denial is a "Not permitted" notice inside the popup with `! details`; any other error is one red line. `!` opens the details over the popup, and Esc returns to it. Text fields keep every letter (`!`, `j`, `k`, `h`, `l` are typed); `ctrl+o` opens details there.
  - Results that arrive while a popup is open update it (progress, the URL review) or update the page behind it; they never draw over it. The request and session guards are unchanged.
  - While a popup is open, `?` does not open the page's Commands panel; the popup's border lists its keys.
  - The flows:

| Flow | Key | Popup |
|---|---|---|
| Share link | Files `s` | medium: expiry choice, review, then the link with `c` copy; the "can't download here" warning inside |
| Show full path | Files `i` | small: the `s3://` path, `c` copy |
| Transfer review | `d`, upload | medium: source → destination, size, overwrite needs `yes` |
| Transfer progress | | small: meter, speed, `Esc` asks "Cancel the transfer? y/N" (`Ctrl+C` cancels at once) |
| Upload from URL | `u` | medium, 2 steps: URL and file name, then the review; Esc on the review returns to the URL |
| Upload from this computer | `u` | large: the file list, over the destination folder |
| Assign user | Access `a` | medium, 2 steps: filtered user list, then the permission; Esc on step 2 returns to the list |
| Add bucket access | user access `a` | medium, 2 steps: filtered bucket list, then the permission |
| New user | Users `c` | medium, 4 steps: name, bucket, permission, review; Esc steps back keeping every answer; Esc on step 1 cancels (asks if a name was typed) |
| New credentials | after create, new key | medium, amber: secret masked, `v` reveal, `c` copy, `s` save (new file only), `a` captured; only Enter closes (asking if unsaved); Esc shows "You won't see this secret again. Press Enter to close." Closing clears the secret from the model. |

- **Responsive tables.**
  - Every table recomputes column widths from the current terminal width on each `tea.WindowSizeMsg`:
    - bucket list
    - file browser
    - Access rows
    - users list
    - key list
    - pickers
    - the Commands menu
  - Rules:
    - Fixed columns (size, date, state) keep their natural width.
    - The name column takes the remaining space and truncates in the middle with `…`, keeping the file extension.
    - Low-priority columns drop out below set widths: dates first, then region or size.
    - Rows never wrap.
    - Tables use the full width, not a fixed maximum.
    - Lists fill the available height.
  - Fixture tests check 60x12, 80x24, 120x40 and 200x50.

Mockups (managed Read + Write key, 80 columns):

```
s3m                                   demo-uploader · Read + Write · profile dev-profile
╭─┤ Files ├─ Access ─ Details ─────────────────────────────────────────── 4 items ─╮
│                                                                                  │
│     s3://demo-media-archive/clients/acme                                         │
│                                                                                  │
│     NAME                                                SIZE  MODIFIED         │
Enter: Open  g: Download  s: Share  p: Upload  /: Filter  Space: Select  m: More
```

```
Commands — Files                                                        (m)
  Enter  Open folder / file panel     available
  g      Download                     available
  s      Temporary download link      available
  p      Upload local file            available
  U      Upload from URL              available
  n      New folder                   available
  d      Delete                       not permitted (policy: Read + Write)
  i      Show full path               available
Enter: Run   Esc: Close
```

```
demo-media-archive  Files  Access  [Details]
Region: us-west-2
Your access with these credentials
  List files           allowed         (policy: Read + Write)
  Download / Share     allowed         (policy: Read + Write)
  Upload / New folder  allowed         (policy: Read + Write)
  Delete               not permitted   (policy: Read + Write)
  Public access        not permitted   (bucket policy not readable)
  Managed users        not permitted   (iam:ListUsers)
```

## Testing

- No live AWS in tests.
- aws layer: reuse the embed-and-override mocks (`mockS3` in `internal/aws/s3_test.go`, `policySafeS3` in `policy_safety_test.go`, `accessDeniedAPIError` in `iam_test.go`), with `&smithy.GenericAPIError{Code: ...}` wrapped in `&smithy.OperationError{...}`.
- TUI: stubs embedding `awsClient.S3API`, driven through `app.Update` (`folder_count_test.go`, `tui_async_test.go`). Screen-fit checks use `assertFixtureBounds` (`screen_fixtures_test.go`).
- Every fix gets a regression test. Existing safety tests (`policy_safety_test.go`, `iam_safety_test.go`, `transfer_safety_test.go`) must stay green unchanged, unless a test asserted the old buggy behaviour; then the PR says so explicitly.

## Delivery

Stacked PRs, merged in order: A → B → E → F → D → G → H → I → J. C is independent. Each merge to `main` triggers auto-release; merging the stack in one sitting collapses into one release, because the release workflow cancels in-progress runs.

| PR | Title | Base |
|---|---|---|
| A | `feat(aws): classify AWS failures` (plus this doc) | main |
| B | `fix: keep working when the bucket policy is unreadable` (#89, plus public-access rollback) | A |
| C | `fix(aws): surface per-object failures when emptying a bucket` | main |
| E | `feat(aws): IAM partial reads, safe user delete, self-readable managed policies` | B |
| F | `fix(cmd): print plain CLI errors once; http-copy never overwrites silently` | E |
| D | `fix(tui): allow uploads when the destination cannot be checked` | F |
| G | `feat(tui): plain error lines with a details view` | D |
| H | `feat(tui): session access record with policy, probe and observed sources` | G |
| I | `feat(tui): per-screen commands menu, capability-aware footers, file panel` | H |
| J | `feat(tui): responsive tables` (plus CHANGELOG for all) | I |

C and D do not edit `CHANGELOG.md`; J adds entries for every PR.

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
