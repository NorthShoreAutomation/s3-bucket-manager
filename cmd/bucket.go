package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/model"
	"github.com/dcorbell/s3m/internal/safetext"
)

var bucketCmd = &cobra.Command{
	Use:   "bucket",
	Short: "Manage S3 buckets",
}

var bucketListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all S3 buckets",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}

		buckets, err := client.ListBuckets(ctx)
		if err != nil {
			if awsClient.Explain(err).Kind == awsClient.KindDenied {
				return &cliError{msg: cliMessage(err), hint: listBucketsHint, err: err}
			}
			return err
		}

		rows := make([]bucketListEntry, 0, len(buckets))
		for _, b := range buckets {
			row := bucketListEntry{Bucket: b, AccessKnown: b.AccessKnown, PublicSettings: "unknown"}
			if b.AccessKnown {
				row.PublicSettings = "blocked"
				if b.IsPublic {
					row.PublicSettings = "not fully blocked"
				}
			} else {
				row.MetadataError = "Public settings could not be read."
			}
			rows = append(rows, row)
		}
		return writeBucketList(cmd.OutOrStdout(), rows, jsonOut)
	},
}

const listBucketsHint = "these credentials may be scoped to one bucket; use --bucket <name> with the TUI, or s3m access show <bucket>."

// bucketListEntry preserves the existing JSON fields and adds metadata status.
type bucketListEntry struct {
	model.Bucket
	AccessKnown    bool
	PublicSettings string
	MetadataError  string `json:",omitempty"`
}

func writeBucketList(out io.Writer, rows []bucketListEntry, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(out, "No buckets found. Create one with: s3m bucket create <name>")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tREGION\tPUBLIC SETTINGS\tCREATED")
	for _, b := range rows {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", safetext.Clean(b.Name), safetext.Clean(b.Region), b.PublicSettings, b.CreationDate.Format("2006-01-02"))
	}
	return w.Flush()
}

var bucketCreateCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "Create a new S3 bucket",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		if err := awsClient.ValidateBucketName(name); err != nil {
			return fmt.Errorf("invalid bucket name %q: %w", name, err)
		}
		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}

		bucketRegion := region
		if bucketRegion == "" {
			bucketRegion = client.Region
		}

		err = client.CreateBucket(ctx, name, bucketRegion)
		if err != nil {
			return createBucketError(name, err)
		}

		if jsonOut {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{
				"name":   name,
				"region": bucketRegion,
				"status": "created",
			})
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Created bucket %q in %s (private by default)\n", name, bucketRegion)
		return nil
	},
}

// createBucketError suggests another name only when the name is taken. The
// hint is generic: it must not print the account ID.
func createBucketError(name string, err error) error {
	hint := fmt.Sprintf("try another name, such as %s-<suffix>; bucket names are shared by all AWS accounts.", name)
	switch awsClient.Explain(err).Code {
	case "BucketAlreadyExists":
		return &cliError{msg: fmt.Sprintf("Could not create bucket: the name %q is already taken.", name), hint: hint, err: err}
	case "BucketAlreadyOwnedByYou":
		return &cliError{msg: fmt.Sprintf("Could not create bucket: you already own a bucket named %q.", name), hint: hint, err: err}
	}
	return err
}

var (
	deleteBucketYes bool
)

var bucketDeleteCmd = &cobra.Command{
	Use:   "delete <name>",
	Short: "Delete an S3 bucket",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}

		// Use the bucket's own region to avoid cross-region 301 redirects.
		bucketRegion := bucketRegionFor(ctx, client, name, cmd.ErrOrStderr())

		// Real-time empty check (CloudWatch stats can be stale)
		empty, err := client.IsBucketEmpty(ctx, name, bucketRegion)
		if err != nil {
			return err
		}
		if !empty {
			return fmt.Errorf("Bucket %q is not empty. Remove all objects first before deleting.", name)
		}

		if !deleteBucketYes {
			question := fmt.Sprintf("Delete bucket %s? This cannot be undone.", safetext.Clean(name))
			ok, err := confirm.Prompt(cmd.InOrStdin(), cmd.OutOrStdout(), question, confirm.TypeName, name)
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(cmd.OutOrStdout(), "Cancelled.")
				return nil
			}
		}

		err = client.DeleteBucket(ctx, name, bucketRegion)
		if err != nil {
			return err
		}

		if jsonOut {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{
				"name":   name,
				"status": "deleted",
			})
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Deleted bucket %q\n", name)
		return nil
	},
}

func init() {
	bucketDeleteCmd.Flags().BoolVar(&deleteBucketYes, "yes", false, "Skip confirmation prompt")

	bucketCmd.AddCommand(bucketListCmd)
	bucketCmd.AddCommand(bucketCreateCmd)
	bucketCmd.AddCommand(bucketDeleteCmd)
	rootCmd.AddCommand(bucketCmd)
}
