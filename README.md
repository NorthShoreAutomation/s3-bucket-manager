# s3m - S3 Bucket Manager

A straightforward TUI and CLI tool for managing AWS S3 buckets, IAM users, credentials, and public/private access.

![s3m browsing a bucket, reviewing a download, creating a share link and checking access](docs/images/demo.gif)

## Screenshots

All names in these images are invented demo data.

| | |
|---|---|
| ![Bucket list](docs/images/buckets.png) | ![File browser](docs/images/files.png) |
| **Buckets.** Every bucket, its region, and what your credentials can do there. | **Files.** Browse folders, select several files, and see your access for the focused item. |
| ![Share link](docs/images/share.png) | ![Transfer progress](docs/images/transfer.png) |
| **Share.** Create a time-limited download link and copy it to the clipboard. | **Transfers.** Uploads and downloads show progress, speed and time remaining. |
| ![Access tab](docs/images/access.png) | ![Details tab](docs/images/details.png) |
| **Access.** Which folders are public, and which s3m-managed users can reach the bucket. | **Details.** Bucket facts, plus which actions your key is allowed to do. |
| ![Permission details](docs/images/permission-details.png) | ![Profile switcher](docs/images/profiles.png) |
| **Permission errors.** `!` explains what was denied, why, and what to ask for. | **Profiles.** Switch AWS profiles; each one's sign-in status is checked. |
| ![Delete confirmation](docs/images/delete-confirm.png) | |
| **Safe deletes.** Anything that can't be undone needs you to type its name. | |

## Install

```bash
go install github.com/dcorbell/s3m@latest
```

Or build from source:

```bash
git clone https://github.com/dcorbell/s3m.git
cd s3m
go build -o bin/s3m .
```

## Prerequisites

- Go 1.26.1+. The module selects the patched Go 1.26.11 build toolchain automatically. Keep automatic toolchain selection enabled.
- An AWS profile in `~/.aws/config`, shared credentials, or environment credentials.
- For browser sign-in, configure AWS single sign-on (SSO) and install AWS CLI v2.
- No minimum IAM permissions: s3m works with whatever your credentials allow (see [Restricted credentials](#restricted-credentials)). Managing users needs IAM (CreateUser, DeleteUser, TagUser and so on). The bucket list needs `s3:ListAllMyBuckets`; without it, open a bucket by name.

## Usage

### TUI Mode

Launch the interactive dashboard:

```bash
s3m                      # Choose a profile before connecting
s3m --profile work       # Open directly with the work profile
s3m --region us-west-2   # Override region
s3m --bucket my-bucket   # Open directly inside bucket (skips bucket list;
                         # use when credentials lack s3:ListAllMyBuckets)
```

**Choose a profile**

The dashboard lists your local AWS profiles and regions on every interactive launch.
Use ↑ and ↓ to select a profile. Press Enter to connect or Esc to quit.
The picker highlights your last choice. It shows a named profile once if it duplicates `default`.
Only the selected profile signs in.

Set `--profile`, `AWS_PROFILE` or `AWS_DEFAULT_PROFILE` to skip the picker.
Choose **Automatic (AWS credential chain)** to use shell credentials or web identity.
This choice also appears when the shared files lack a `default` profile, so you can use instance or container roles.
With no local profiles, s3m uses the usual AWS credential chain.
The picker saves only the selected name in `~/.config/s3m/last-profile` or under `$XDG_CONFIG_HOME/s3m`.

**SSO sign-in**

If your SSO session is missing or expired, the dashboard asks before opening your browser.
Type `y` and press Enter. Complete sign-in in the browser.
The dashboard retries startup once with your original profile, region and bucket.
For a role that uses another profile, s3m signs in through the source profile.

Subcommands, redirected input or output, and `--json` skip the picker and browser sign-in.
Run the suggested command, such as `aws sso login --profile work`, then retry.

**Keyboard shortcuts:**

Press `?` on any screen for its full command list. Each panel's bottom border shows the main keys.

- **Everywhere:** `↑`/`↓` (or `k`/`j`) move, `Enter` opens, `Esc` goes back, `/` filters, `r` refreshes, `p` switches AWS profile, `!` explains the last error, `q` quits.
- **Buckets:** `o` opens a bucket by name, `c` creates one, `x` deletes one. `U` opens Managed users.
- **Files:** `d` downloads, `u` uploads (from this computer or a URL), `s` creates a share link, `n` makes a folder, `x` deletes. `Space` selects, `a` selects all shown or clears the selection, `i` shows the full path.
- **Tab** switches between Files, Access and Details. On Access, `e` edits public or user access, `a` adds a user and `x` removes one.
- **Managed users:** `c` creates a user, `e` reviews their permission, `a` assigns a bucket, `K` manages access keys, `x` deletes the user, `R` refreshes s3m policies. In Access keys, `c` creates a key, `t` turns it on or off, and `x` deletes an inactive key.

Filtering ignores case, matches any part of a name, and narrows the list as you type. `Enter` keeps the filter; `Esc` clears it.

**Confirmations:** anything that can't be undone asks you to type its name. Changes that break access, such as removing access or changing public access, ask for `yes`. Safe actions need only `Enter`.

**Temporary download links:**

Select a file, press `s`, choose 1 hour, 24 hours, 7 days, or Custom, then review and generate.
Custom durations accept whole minutes, hours, or days, such as `30m`, `2h`, or `3d`, within 1 minute to 7 days.
The app copies the generated link. If copying fails, press `c` to retry the same link or `s` to show it.
Anyone with the link can download while access remains valid.

Temporary credentials can expire before the selected duration. The app asks before using a known shorter session lifetime.
The displayed expiration is an upper limit. Policies, revoked credentials, or session expiry can end access sooner.
Signing does not change public access settings. Existing public grants remain active until you change them separately.

**Credentials and access keys:**

Secrets start masked. Reveal, copy, or save them before leaving the one-time credential screen.
Saving creates a new, key-specific file with owner-only permissions and refuses to replace an existing file.
Creating a replacement key leaves the previous key active. Update dependent applications before explicitly deactivating it.
Delete an inactive key only after verifying its replacement. IAM allows two keys per user.

### CLI Mode

```bash
# Buckets
s3m bucket list
s3m bucket create my-bucket --region us-west-2
s3m bucket delete my-bucket --yes

# Users (IAM users with bucket-scoped access)
s3m user list
s3m user create alice --buckets my-bucket,other-bucket
s3m user delete alice --yes
s3m user rotate-key alice

# Access control (prefix-level public/private)
s3m access show my-bucket
s3m access set my-bucket --prefix installers/ --public --yes
s3m access set my-bucket --prefix data/ --private
s3m access set my-bucket --public  # Whole bucket

# HTTP to S3 streaming copy
s3m http-copy 'https://example.com/big.zip' s3://my-bucket/inbox/
s3m http-copy 'https://foo.wetransfer.com/downloads/<id>/<hash>' s3://my-bucket/inbox/
s3m http-copy 'https://example.com/big.zip' s3://my-bucket/exact/key.zip --part-size 256MiB
```

`http-copy` streams the response body straight into S3 via multipart upload —
no local disk buffering. When the URL host matches `wetransfer.com`, the share
link is first resolved to its direct CloudFront download URL.

Part size is auto-computed from `Content-Length` to stay under S3's 10,000-part
cap (files up to ~700 GB need ≥70 MiB parts). Override with `--part-size` if
the source omits `Content-Length`. Memory cost is roughly `partSize × concurrency`
(default concurrency 5), so 128 MiB parts use ~640 MiB RAM.

**Flags:**
- `--profile` AWS profile name
- `--region` AWS region
- `--bucket` Open TUI directly inside the given bucket (skips bucket list)
- `--json` Machine-readable JSON output
- `--yes` Skip confirmation prompts (for scripting)

## How It Works

### Buckets
- Creates buckets with public access blocked by default
- Shows region and known or unknown public block settings, without claiming verified public reachability
- Shows dated daily object counts and Standard storage size when CloudWatch samples are available

### Users
- Creates IAM users tagged `s3m:managed=true`
- Attaches inline policies granting S3 access to specified buckets
- Generates access keys and displays credentials (one-time view)
- Only shows and changes users it created. It refuses to change a user without the tag.
- Shows a policy edited outside s3m as "Customised" and never rewrites it

### Access Control
- Toggle entire prefixes (folders) between public and private
- Public access uses bucket policies with `s3:GetObject` grants to `*`
- Each prefix gets its own policy statement (e.g., `s3m-public-installers`)
- Folder prefixes must end with `/`; wildcards and policy variables are refused
- Refuses to make a folder public while the bucket policy has other public statements
- Removing all public prefixes re-enables full public access blocking

### Restricted credentials
s3m works with keys that can do only part of the job, such as a key that can upload to one bucket.
- When AWS denies a call, s3m keeps going with what it can read. It shows "not permitted" where something is missing, and `!` explains what to ask an administrator for.
- When you open a bucket or folder, s3m checks what your key can do and shows the result in the Info panel. Download access is checked with a read-only request. Upload and delete are checked without writing anything. If a check is impossible, s3m says why.
- s3m never shows request IDs, ARNs or account IDs.
- Users that s3m creates can read their own inline policies (`iam:GetUserPolicy` on themselves only), so s3m can show them their access. If that grant would push the policy over IAM's 2,048-character limit, s3m leaves it out (`s3m user create` says so), and checks that key's access instead. Press `R` on Managed users to give existing users the grant.
- `--no-probe` turns these checks off. They are also off when a custom S3 endpoint is set.

## License

MIT
