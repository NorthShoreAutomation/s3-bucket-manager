# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]
### Changed
- AWS SDK for Go v2 modules updated to v1.49.0 (config v1.33.26, credentials v1.21.7, s3 v1.117.1, s3/manager v1.23.34, iam v1.69.0, sts v1.54.0, cloudwatch v1.77.1), smithy-go to v1.28.13, golang.org/x/sys to v0.50.0 (fixes GO-2026-5024 on Windows), and golang.org/x/text to v0.44.0 (fixes GO-2026-6629 and GO-2026-5970).

### Fixed
- Upload and New folder no longer show as "not permitted" in a folder where another policy denies reads but allows writes. The upload check is refused there for the read, so s3m now confirms reads before calling a refusal a denial; when it can't, Upload stays unknown and works or fails on first use. Fixes #113.
- An upload from a URL whose source stops sending in the middle of a part shows "source stalled" instead of "sending…". "sending…" now means a whole part has been read and is being sent to S3. Fixes #114.
- New downloads work on FAT32, exFAT and network drives without hard links. s3m falls back to creating the file exclusively and copying into it, so it still never replaces an existing file. Part of #106.
- `~` works in the download destination, as it does in the upload file picker. Both also accept `~\`. Part of #106.
- New downloads work on FAT32, exFAT and network drives without hard links. s3m falls back to creating the file exclusively and copying into it, so it still never replaces an existing file. On those drives the file appears while it is being written, and is removed if the copy fails. Part of #106.
- `~` works in the download destination, as it does in the upload file picker. On Windows both also accept `~\`. Part of #106.
- The upload file picker opens symbolic links to folders, such as `/tmp` on macOS, instead of listing them as files and trying to upload a folder. A broken link is listed as "Broken" and can't be selected. Part of #106.
- The upload file picker no longer lets you select a FIFO, device or socket, or a link to one, which made the upload hang. They are listed as "Special" and can't be selected. The upload also checks the file when it opens it, without blocking, so a file swapped for one of these after you pick it fails with "not a regular file" instead of hanging. Part of #106.
- Startup can't hang on the recent-buckets file if it is swapped for a FIFO or device: it is opened without blocking and checked on the open file. Part of #106.
- On Windows, the suggested download name is one Windows can create: `: * ? " < > |`, `\` and control characters become `_`, a trailing dot or space is dropped, and device names such as `CON`, `NUL`, `COM1`, `COM¹`, `CONIN$` or `aux.txt` get a `_` prefix. Part of #106.
- The tests build on Windows: the FIFO test is now Unix-only. Part of #106.
- A `credential_process` helper never reads the terminal while the TUI runs. When expired credentials need a helper that prompts (SSO, MFA, a password), the request fails at once and says to refresh them outside s3m and press r, naming the profile. Before, the helper fought the TUI for keystrokes or hung. Command-line commands still let it prompt. Fixes #112.
- A `credential_process` helper never reads the terminal while the TUI runs. When expired credentials need a helper that prompts (SSO, MFA, a password), the request fails at once and says to refresh them outside s3m and press r, naming the profile. Before, the helper fought the TUI for keystrokes or hung. Command-line commands still let it prompt. Not yet on Windows, where the TUI needs the console as its standard input. Fixes #112.
- The `p` dialog sends no request for a profile whose settings can't be read; its row says so. Before, it signed in to it as if it had no `credential_process`.

### Security
- Error lines no longer show an account ID inside an AWS hostname, such as an access point or S3 Control host, or after "account", as in `account.123456789012`. Timestamps in file and object names, such as `backup-202612031030.tar`, are still kept. Fixes #115.
- The full message in the error details (`!`) no longer shows request IDs, host IDs, ARNs or account IDs. The rest of the message is shown whole.

## [1.0.0] - 2026-12-03
### Added
- **Restricted credentials.** When AWS denies a call, s3m keeps working with what it can read and says what is missing, instead of failing. Fixes #89.
- **Your access, checked up front.** Opening a bucket or folder checks what your key can do: list, download, upload, delete, share, read public settings, change public access and manage users. The Info panel shows the result. Commands you can't use are marked "not permitted" in footers and in `?`. Your s3m policy is a minimum, not a limit: an action another policy allows shows as allowed once it works, and a Read bucket where an upload works reads "Read + Write" in the top bar.
- **Permission errors in plain words.** Errors appear as one line. `!` opens the details: what was denied, why, and what to ask an administrator for. Request IDs, ARNs and account IDs are never shown.
- `o` opens a bucket by name when the key can't list buckets. `--bucket` does the same from the command line.
- `p` switches AWS profile. The dialog checks each profile's identity, type, region and sign-in status. `credential_process` profiles may prompt, so they are checked only when you switch to them.
- `?` lists every command of the current screen.
- The current folder's `s3://` path is shown above the file list.
- `--no-probe` turns off the permission checks that try an action without changing anything.
- `--allow-private-network` lets `http-copy` fetch from private addresses. This is off by default.

### Changed
- New layout: bordered panels with an Info panel beside the list, key hints in panel borders, and task dialogs as popups over the screen they came from.
- **Keys changed.** `d` downloads, `u` uploads (from this computer or a URL), `x` deletes, `p` switches profile, and `U` opens Managed users.
- **Confirmations by risk.** Anything that can't be undone asks you to type its name; for an access key, its last 4 characters. Changes that break access, such as deactivating a key, removing access or changing public access, ask you to type `yes`. Safe actions need only Enter. `s3m user delete` and `s3m bucket delete` also ask for the name; `--yes` still skips the prompt.
- **Sizes and speeds use binary units** (KiB, MiB, GiB, TiB), matching the 1024-based maths, in the TUI and the CLI. The AWS console labels the same numbers MB and GB. CLI output changes with it: a terabyte now reads `1.0 TiB` where it used to read `1024.0 GiB`, and a value just under a unit boundary rounds up into the larger unit (`1.0 MiB`, not `1024.0 KiB`).
- A policy edited outside s3m is shown, never rewritten: "Customised policy — edit in IAM". A public folder whose grant was edited outside s3m shows as "Public (customised)".
- s3m changes only IAM users tagged `s3m:managed=true`, and refuses when it can't read the tags.
- Public folders must end with `/`. Wildcards and policy variables are refused. Making a folder public is refused while the bucket policy has other public statements. Removing the last public grant turns the public access block back on.
- Managed users can read their own inline policies (`iam:GetUserPolicy` on their own user only), so s3m can show their access. This includes any other inline policy attached to that user, not only s3m's. Policy ARNs use the account's partition, which fixes GovCloud and China.
- `http-copy` never overwrites an existing object without `--overwrite`.
- The bucket and users screens were rebuilt internally (#108). Visible effects: the bucket loading spinner keeps running while Users is open, and the Access border offers "Enter edit" for public access while the policy is still being read.
- **`s3m access show` fails when public access is unknown.** If the bucket policy can't be read, it still prints every prefix as `unknown` (`"IsPublic": null` with `--json`), then exits 1. Scripts no longer read unknown as private.

### Fixed
- Access status works when `s3:GetBucketPolicy` is denied (#89).
- Emptying a bucket reports the objects it could not delete, and cancelling stops the retry wait.
- An upload that is sending a part shows "sending…" instead of a frozen speed; a download that stops moving shows "stalled".
- Uploads are allowed when the destination can't be checked first.
- The CLI prints each error once, in plain words.
- Folders whose keys contain control characters can be listed, counted and deleted.
- A hidden quit prompt no longer takes keystrokes. `!` details are no longer missing. The cursor no longer jumps after a refresh. A stray "context canceled" no longer appears after a cancel.
- Key hints match what your permissions allow. Notices no longer hide the cursor. Dialogs fit small terminals. Long paths in dialogs break after a `/`.

### Security
- Names, keys and error text can't inject terminal escape sequences. Hidden and direction-changing characters show as visible escapes, such as `\x1b` and `\u202e`.
- `http-copy` and URL upload refuse loopback, private, link-local and cloud metadata addresses, including after redirects and DNS rebinding.
- Signed URLs, passwords in URLs and WeTransfer hashes are redacted from output and errors, and `http-copy` sends no `Referer` on a redirect, so a signed source URL never reaches the next host.
- s3m never rewrites a policy it can't round-trip exactly, so an edit can't turn a Deny into an Allow or drop a Condition.
- Saved credential files are created exclusively, with mode 0600, and never follow symlinks. `recent.json` is size-limited and validated.
- The build toolchain is Go 1.26.11, with no reachable standard-library vulnerabilities.

## Earlier changes (0.6.0 – 0.8.1)
These releases were recorded here without per-version headings. See the GitHub releases for each version.

### Added
- Live name filtering with `/` for buckets, current-folder files, managed users, and pickers. Escape restores the full list.
- Temporary download links for individual files, with preset or custom durations, credential-expiry confirmation, clipboard retry, and a full-link display.
- Guided access-key management with explicit creation, reversible deactivation, and confirmation before deleting an inactive key.

### Changed
- Buckets open into Files. Access and Details have separate views. Enter opens folders, and permission changes require review.
- Uploads review their destinations and require explicit overwrite consent. Downloads use a temporary file and publish completed output.
- Credentials start masked and save to new key-specific files with owner-only permissions. Leaving requires saving or acknowledging capture.
- Lists and dialogs fit compact terminals, support paging, and preserve visible focus. Help follows the current screen.
- File browsing separates the location and controls from the table with horizontal rules, a shaded column header, aligned sizes, and distinct focused-file and checked-item labels.
- Refresh uses `r`; key management uses `K`. File sharing uses `s`, with `c` as a compatibility shortcut to the Share dialog.

### Fixed
- Builds select Go 1.26.8 to avoid vulnerabilities in the previous Go 1.26.1 standard library.
- Delayed resource responses no longer replace newer listings or disappear after switching screens.
- Public settings, partial IAM listings, unavailable key counts, and missing CloudWatch metrics retain explicit unknown states.
- Cancellation waits for operation completion and preserves returned credentials and completed changes.
- Stopped folder and selection deletes retain their completed-deletion counts through refresh. Delayed folder counts and errors cannot attach to another bucket or a newer browse request.
- Release pipeline: `auto-release.yml` now explicitly dispatches `release.yml` via `gh workflow run` after pushing the version tag. Tag pushes made with `GITHUB_TOKEN` do not trigger workflows (GitHub anti-recursion rule), so `release.yml` never ran for v0.1.0–v0.6.0 despite the tags being created. `release.yml` gains a `workflow_dispatch` trigger with a `tag` input so the dispatched run (and manual backfills) can check out the right tag before running GoReleaser.
- Empty bucket detail view no longer leaves the user stuck. `[n]` New folder, `[p]` Upload, and `[U]` URL upload now work directly from the bucket-detail / prefix-list view and target the bucket root, and are advertised in the footer help. Previously these keys were only wired up inside the browse view, so a freshly created bucket had no path to add content other than first adding a "prefix".

### Added
- Progress bar, transfer rate, percentage complete, and ETA for local-file uploads (`[p]`) and object downloads (`[g]`) in the TUI browse view.
- `[esc]` cancels an in-flight upload or download.
- New `internal/progress` package providing a shared counting `io.Reader` and rate/duration formatters reused by URL upload, local upload, download, and the HTTP-copy path.

### Changed
- `aws.Client.DownloadObject` now also returns the object's size, enabling percentage and ETA display during downloads.
- Local file upload (`[p]`) now uses multipart upload (`UploadStream`) instead of single-shot `PutObject`. This both supports large files (>5 GiB) and fixes an HTTP 411 (Length Required) regression from wrapping `*os.File` in the new `progress.Reader`, which masked the file's seekability that `PutObject` relied on for `Content-Length`.

### Added
- Create a new folder while browsing inside a bucket — press `[n]` in the file browser to enter a folder name, then auto-navigate into it so files can be uploaded immediately.

### Fixed
- File download (`g`) in the S3 file browser now uses concurrent ranged GETs via `manager.Downloader` instead of a single streaming `GetObject`, improving speed and reliability on large files.
- Region auto-detection removes the need to pass `--region` manually when a bucket lives in a non-default region. `ListBuckets` now reads the region directly from the S3 API response, and `--bucket <name>` resolves the bucket region via `HeadBucket`, which works with bucket-scoped credentials that lack `s3:GetBucketLocation`. Eliminates the `PermanentRedirect` / HTTP 301 errors on cross-region buckets (e.g. `ListObjectsV2` failures).
- Bucket detail view no longer blocks on IAM `ListUsers` 403 errors. When credentials cannot list IAM users (common for bucket-scoped keys), the user-access panel shows "IAM access denied — cannot list managed users with these credentials" instead of a raw AWS error.

### Added
- `--bucket <name>` CLI flag: opens the TUI directly inside the given bucket, skipping the bucket list. Enables use with credentials that lack `s3:ListAllMyBuckets`. Esc from the bucket view quits when launched this way.

### Added
- HTTP-to-S3 streaming copy — upload a remote file (including WeTransfer share links) straight into S3 via multipart upload without a local disk round-trip
  - CLI: `s3m http-copy <url> s3://<bucket>/<key-or-prefix>/` with `--part-size` and `--concurrency` flags
  - TUI: `[U]` keybinding in the S3 file browser opens a URL upload modal with live progress bar, rate, and ETA
  - WeTransfer share links are auto-resolved to their direct download URL before streaming
  - Part size is auto-computed from `Content-Length` to stay under S3's 10,000-part cap (supports files up to 5 TiB)

## [0.5.0] - 2026-04-12
### Added
- add file download (g) and upload (p) to S3 browser (#7)
### Added
- Download file from S3 via `[g]` (get) key in file browser — saves selected file to current working directory
- Upload file to S3 via `[p]` (put) key in file browser — opens a local file picker that mirrors the S3 browser's look and feel for filesystem navigation and file selection

### Changed
- Renamed "add prefix" keybinding from `[p]` to `[c]` in prefix list view for consistency with bucket list's `[c] Create`

## [0.4.0] - 2026-04-12
### Added
- add [c] keybinding to copy public URL to clipboard (#5)
### Added
- Press `c` in file browser to copy the public URL of the selected file or folder to the clipboard

## [0.3.0] - 2026-04-12
### Added
- add page up/down navigation to bucket list and file browser (#6)

### Added
- Page Up / Page Down keyboard navigation in bucket list and file browser views

## [0.2.0] - 2026-04-12
### Added
- add permission-level access management (#4)

### Added
- Per-bucket permission levels: `read`, `read-write`, `read-write-delete` for managed IAM users
- Multi-part upload actions (AbortMultipartUpload, ListMultipartUploadParts, ListBucketMultipartUploads) included in write permission levels
- TUI user detail view: press Enter on a user to see their bucket access with permission levels
- TUI bucket detail view: USER ACCESS section showing assigned users and their permissions inline
- Add, remove, and cycle permissions from both user detail and bucket detail views
- Bucket picker and user picker for granting access (filters out already-assigned items)
- Permission selector (1/2/3) during user creation and when adding access
- Context-sensitive help bar in bucket detail view (adapts to cursor section)
- `--permission` flag on `s3m user create` CLI command (default: `read-write-delete`)
- Backward compatibility: existing users with legacy policies detected as `read-write-delete`

### Changed
- IAM policies now generate one statement per bucket with permission-scoped actions (was single statement for all buckets)
- User creation flow includes permission level selection step
- `CreateManagedUser` accepts per-bucket permission levels instead of plain bucket names

## [0.1.0] - 2026-04-10
### Added
- s3m - Go TUI for S3 bucket, user, and access management (#1)

### Fixed
- Resolved all golangci-lint errors: goimports formatting, errcheck exclusions, revive unused-parameter, ST1005 capitalized error strings, and removed unused code
- Added `ui` as valid conventional commit type in commit-lint workflow

### Changed
- Merged access control into bucket detail view; press Enter on a bucket to manage public/private access for the bucket and individual prefixes
- Removed separate `[a] Access` screen from the dashboard

### Added
- GitHub Actions CI/CD: lint, test, build, and security (govulncheck) on PR/push
- Conventional commit validation workflow for PR titles and commit messages
- Auto-release workflow with semantic version bumping and CHANGELOG updates on push to main
- GoReleaser-based release workflow triggered by tag push (darwin/linux, amd64/arm64)
- Dependabot configuration for Go modules and GitHub Actions
- Build version injection via ldflags (`s3m --version`)
- Interactive TUI dashboard with Bubble Tea
- TUI screens for buckets, users, and access control
- CLI subcommands: `bucket list/create/delete`
- CLI subcommands: `user list/create/delete/rotate-key`
- CLI subcommands: `access show/set`
- AWS credential resolution via `~/.aws/credentials` with `--profile` support
- IAM user management with `s3m:managed=true` tagging
- Bucket-scoped IAM policies for created users
- Prefix-level public/private access control via bucket policies
- One-time credential display with save-to-file option
- `--json` output flag for all CLI commands
- `--yes` flag to skip confirmation prompts
- Plain-language error messages with actionable suggestions
- Makefile with build, install, test, format, and lint targets
