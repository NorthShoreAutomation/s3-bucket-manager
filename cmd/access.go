package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/errtext"
	"github.com/dcorbell/s3m/internal/model"
	"github.com/dcorbell/s3m/internal/safetext"
)

var accessCmd = &cobra.Command{
	Use:   "access",
	Short: "Manage public/private access for buckets and prefixes",
}

var accessShowCmd = &cobra.Command{
	Use:   "show <bucket>",
	Short: "Show public/private status of bucket prefixes",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		bucket := args[0]
		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}

		bucketRegion, err := client.GetBucketRegion(ctx, bucket)
		if err != nil {
			return err
		}

		prefixes, err := client.ListPrefixes(ctx, bucket, bucketRegion)
		if err != nil {
			return err
		}

		if len(prefixes) == 0 {
			if jsonOut {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "[]")
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Bucket %q has no prefixes (folders).\n", bucket)
			return nil
		}

		accesses, err := client.GetPrefixAccessStatus(ctx, bucket, bucketRegion, prefixes)
		return writePrefixAccess(cmd.OutOrStdout(), accesses, err, jsonOut)
	},
}

// prefixAccessJSON is one --json entry. IsPublic is null when the state is
// unknown, so a script never reads unknown as private.
type prefixAccessJSON struct {
	Prefix     string
	IsPublic   *bool
	Known      bool
	Customised bool
}

// writePrefixAccess prints prefix access. A policy read that was denied is not
// fatal for the output: each prefix is shown as unknown (IsPublic null in
// JSON). The command still fails after printing whenever any prefix is
// unknown, so automation that checks the exit status or looks for PUBLIC is
// not told everything is private.
func writePrefixAccess(out io.Writer, accesses []model.PrefixAccess, err error, asJSON bool) error {
	if err != nil && !errors.Is(err, awsClient.ErrPolicyUnreadable) {
		return err
	}
	if asJSON {
		entries := make([]prefixAccessJSON, 0, len(accesses))
		for _, a := range accesses {
			e := prefixAccessJSON{Prefix: a.Prefix, Known: a.Known, Customised: a.Customised}
			if a.Known {
				public := a.IsPublic
				e.IsPublic = &public
			}
			entries = append(entries, e)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if encErr := enc.Encode(entries); encErr != nil {
			return encErr
		}
	} else {
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintf(w, "PREFIX\tACCESS\n")
		for _, a := range accesses {
			access := "unknown"
			if a.Known {
				access = "private"
				if a.IsPublic {
					access = "PUBLIC"
				}
				if a.IsPublic && a.Customised {
					access = "PUBLIC (customised)"
				}
			}
			fmt.Fprintf(w, "%s\t%s\n", safetext.Clean(a.Prefix), access)
		}
		if flushErr := w.Flush(); flushErr != nil {
			return flushErr
		}
	}
	unknown := 0
	for _, a := range accesses {
		if !a.Known {
			unknown++
		}
	}
	if unknown == 0 {
		return nil
	}
	noun := "prefixes"
	if unknown == 1 {
		noun = "prefix"
	}
	reason := "s3m could not determine it"
	if err != nil {
		reason = errtext.PolicyUnreadable(err)
	}
	return &cliError{msg: fmt.Sprintf("Public access is unknown for %d %s: %s.", unknown, noun, strings.ToLower(reason[:1])+reason[1:]), err: err}
}

var (
	accessPrefix  string
	accessPublic  bool
	accessPrivate bool
	accessYes     bool
)

var accessSetCmd = &cobra.Command{
	Use:   "set <bucket>",
	Short: "Set public/private access for a bucket or prefix",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		bucket := args[0]
		out, warnings := cmd.OutOrStdout(), cmd.ErrOrStderr()

		if !accessPublic && !accessPrivate {
			return fmt.Errorf("Specify --public or --private")
		}
		if accessPublic && accessPrivate {
			return fmt.Errorf("Cannot set both --public and --private")
		}

		// The empty prefix is the whole bucket; any other prefix is a folder.
		prefix := accessPrefix
		if prefix != "" && !strings.HasSuffix(prefix, "/") {
			prefix += "/"
			fmt.Fprintf(warnings, "Note: using prefix %q; folder prefixes end with \"/\".\n", prefix)
		}
		target := bucket
		if prefix != "" {
			target = bucket + "/" + prefix
		}
		shown := safetext.Clean(target)
		if accessPublic {
			if err := awsClient.ValidatePublicPrefix(prefix); err != nil {
				return err
			}
		}

		ctx := context.Background()
		client, err := connect(ctx)
		if err != nil {
			return err
		}
		bucketRegion, err := client.GetBucketRegion(ctx, bucket)
		if err != nil {
			return err
		}

		if accessPublic && !accessYes {
			question := fmt.Sprintf("Make %s PUBLIC? Anyone on the internet will be able to read its contents.", shown)
			ok, err := confirm.Prompt(cmd.InOrStdin(), out, question, confirm.TypeYes, "")
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(out, "Cancelled.")
				return nil
			}
		}

		if accessPublic {
			if err := client.SetPrefixPublic(ctx, bucket, prefix, bucketRegion); err != nil {
				return err
			}
			if jsonOut {
				return json.NewEncoder(out).Encode(map[string]string{"target": target, "access": "public"})
			}
			fmt.Fprintf(out, "Set %s to PUBLIC\n", shown)
			return nil
		}

		removed, err := client.RemovePublicGrant(ctx, bucket, prefix, bucketRegion)
		if err != nil {
			return err
		}
		return writePrivateResult(out, target, removed, jsonOut)
	},
}

// writePrivateResult says exactly what --private did: it removed s3m's public
// grant, or there was none and nothing changed. Other grants may still apply.
func writePrivateResult(out io.Writer, target string, removed, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]any{"target": target, "access": "private", "changed": removed})
	}
	target = safetext.Clean(target)
	if removed {
		_, err := fmt.Fprintf(out, "Removed public grant for %s\n", target)
		return err
	}
	_, err := fmt.Fprintf(out, "No s3m public grant existed for %s; nothing changed\n", target)
	return err
}

func init() {
	accessSetCmd.Flags().StringVar(&accessPrefix, "prefix", "", "Prefix (folder) to set access for (omit for whole bucket)")
	accessSetCmd.Flags().BoolVar(&accessPublic, "public", false, "Make public")
	accessSetCmd.Flags().BoolVar(&accessPrivate, "private", false, "Make private")
	accessSetCmd.Flags().BoolVar(&accessYes, "yes", false, "Skip confirmation prompt")

	accessCmd.AddCommand(accessShowCmd)
	accessCmd.AddCommand(accessSetCmd)
	rootCmd.AddCommand(accessCmd)
}
