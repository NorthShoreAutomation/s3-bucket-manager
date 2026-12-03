package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/model"
	"github.com/dcorbell/s3m/internal/safetext"
	"github.com/dcorbell/s3m/internal/secretfile"
)

var userCmd = &cobra.Command{
	Use:   "user",
	Short: "Manage IAM users for S3 access",
}

var userListCmd = &cobra.Command{
	Use:   "list",
	Short: "List s3m-managed IAM users",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}

		users, listErr := client.ListManagedUsers(ctx)
		return writeUserList(cmd.OutOrStdout(), cmd.ErrOrStderr(), users, listErr, jsonOut)
	},
}

func writeUserList(out, warnings io.Writer, users []model.User, listErr error, asJSON bool) error {
	if listErr != nil && len(users) == 0 {
		return listErr
	}
	if listErr != nil {
		fmt.Fprintf(warnings, "Warning: user metadata is incomplete: %s\n", safetext.Clean(cliMessage(listErr)))
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(users)
	}
	if len(users) == 0 {
		_, err := fmt.Fprintln(out, "No s3m-managed users found. Create one with: s3m user create <username> --buckets <bucket1,bucket2>")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "USERNAME\tKEYS\tCREATED")
	for _, u := range users {
		count := "unknown"
		if u.KeyCountKnown {
			count = fmt.Sprint(u.KeyCount)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", safetext.Clean(u.Name), count, u.CreateDate.Format("2006-01-02"))
	}
	return w.Flush()
}

var (
	userBuckets    string
	userPermission string
	deleteUserYes  bool
)

var userCreateCmd = &cobra.Command{
	Use:   "create <username>",
	Short: "Create an IAM user with S3 bucket access",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		username := args[0]
		if userBuckets == "" {
			return fmt.Errorf("Specify which buckets this user can access with --buckets <bucket1,bucket2>")
		}

		// Validate permission level
		perm := model.PermissionLevel(userPermission)
		switch perm {
		case model.PermRead, model.PermReadWrite, model.PermReadWriteDelete:
			// valid
		default:
			return fmt.Errorf("Invalid permission level %q. Must be one of: read, read-write, read-write-delete", userPermission)
		}

		buckets, err := parseBucketList(userBuckets)
		if err != nil {
			return err
		}
		accesses := make([]model.BucketAccess, 0, len(buckets))
		for _, b := range buckets {
			accesses = append(accesses, model.BucketAccess{
				Bucket:     b,
				Permission: perm,
			})
		}

		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}

		key, written, err := client.CreateManagedUserReport(ctx, username, accesses)
		if err != nil {
			return err
		}
		if written.SelfReadOmitted {
			fmt.Fprintln(cmd.ErrOrStderr(), "Note: "+awsClient.SelfReadOmittedNote)
		}

		if jsonOut {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(key)
		}

		fmt.Fprintln(cmd.OutOrStdout(), "User created successfully!")
		fmt.Fprintln(cmd.OutOrStdout())
		fmt.Fprintf(cmd.OutOrStdout(), "  Username:       %s\n", safetext.Clean(key.UserName))
		fmt.Fprintf(cmd.OutOrStdout(), "  Access Key ID:  %s\n", key.AccessKeyID)
		fmt.Fprintf(cmd.OutOrStdout(), "  Secret Key:     %s\n", key.SecretAccessKey)
		fmt.Fprintf(cmd.OutOrStdout(), "  Buckets:        %s\n", strings.Join(buckets, ", "))
		fmt.Fprintf(cmd.OutOrStdout(), "  Permission:     %s\n", perm)
		fmt.Fprintln(cmd.OutOrStdout())
		fmt.Fprintln(cmd.OutOrStdout(), "  WARNING: This is the only time the secret key will be shown.")
		fmt.Fprintln(cmd.OutOrStdout())

		if askYesNo(cmd.InOrStdin(), cmd.OutOrStdout(), "Save credentials to file? [y/N]: ") {
			return saveCredentials(cmd.OutOrStdout(), key.UserName, key.AccessKeyID, key.SecretAccessKey)
		}
		return nil
	},
}

// parseBucketList splits a comma-separated --buckets value. Each entry is
// trimmed and must be a plain bucket name: wildcards, patterns and ARNs would
// widen the user's policy, so they are rejected.
func parseBucketList(value string) ([]string, error) {
	parts := strings.Split(value, ",")
	buckets := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if !awsClient.ValidBucketName(name) {
			return nil, fmt.Errorf("%q is not a valid bucket name; list exact bucket names (wildcards and patterns are not allowed)", name)
		}
		buckets = append(buckets, name)
	}
	return buckets, nil
}

// askYesNo prints question and reports whether the answer is y or Y. Any
// other answer, or no input, is no.
func askYesNo(in io.Reader, out io.Writer, question string) bool {
	fmt.Fprint(out, question)
	answer, _ := bufio.NewReader(in).ReadString('\n')
	answer = strings.TrimSpace(answer)
	return answer == "y" || answer == "Y"
}

// saveCredentials writes the key to a new 0600 file in the home directory.
// It never overwrites an existing file or follows a symlink, and refuses when
// the home directory cannot be resolved.
func saveCredentials(out io.Writer, username, keyID, secret string) error {
	path, err := secretfile.CredentialPath(username, keyID)
	if err != nil {
		return fmt.Errorf("Could not save credentials: %w", err)
	}
	if err := secretfile.SaveCredentials(path, username, keyID, secret); err != nil {
		return fmt.Errorf("Could not save credentials to %s: %w", path, err)
	}
	fmt.Fprintf(out, "Credentials saved to %s\n", safetext.Clean(path))
	return nil
}

var userDeleteCmd = &cobra.Command{
	Use:   "delete <username>",
	Short: "Delete an s3m-managed IAM user",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		username := args[0]
		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}

		if !deleteUserYes {
			question := fmt.Sprintf("Delete user %s? Their access keys and policies will be removed. This cannot be undone.", safetext.Clean(username))
			ok, err := confirm.Prompt(cmd.InOrStdin(), cmd.OutOrStdout(), question, confirm.TypeName, username)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(cmd.OutOrStdout(), "Cancelled.")
				return nil
			}
		}

		err = client.DeleteManagedUser(ctx, username)
		if err != nil {
			return err
		}

		if jsonOut {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{"username": username, "status": "deleted"})
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Deleted user %q and all their access keys\n", username)
		return nil
	},
}

var userRotateKeyCmd = &cobra.Command{
	Use:   "rotate-key <username>",
	Short: "Generate a new access key for a user",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		username := args[0]
		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}

		key, err := client.RotateAccessKey(ctx, username)
		if err != nil {
			return err
		}

		if jsonOut {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(key)
		}

		fmt.Fprintln(cmd.OutOrStdout(), "New access key created!")
		fmt.Fprintln(cmd.OutOrStdout())
		fmt.Fprintf(cmd.OutOrStdout(), "  Access Key ID:  %s\n", key.AccessKeyID)
		fmt.Fprintf(cmd.OutOrStdout(), "  Secret Key:     %s\n", key.SecretAccessKey)
		fmt.Fprintln(cmd.OutOrStdout())
		fmt.Fprintln(cmd.OutOrStdout(), "  WARNING: This is the only time the secret key will be shown.")
		return nil
	},
}

func init() {
	userCreateCmd.Flags().StringVar(&userBuckets, "buckets", "", "Comma-separated list of bucket names to grant access to (required)")
	userCreateCmd.MarkFlagRequired("buckets")
	userCreateCmd.Flags().StringVar(&userPermission, "permission", "read-write-delete", "Permission level: read, read-write, or read-write-delete")
	userDeleteCmd.Flags().BoolVar(&deleteUserYes, "yes", false, "Skip confirmation prompt")

	userCmd.AddCommand(userListCmd)
	userCmd.AddCommand(userCreateCmd)
	userCmd.AddCommand(userDeleteCmd)
	userCmd.AddCommand(userRotateKeyCmd)
	rootCmd.AddCommand(userCmd)
}
