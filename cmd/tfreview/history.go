package main

import (
	"fmt"
	"strings"

	"github.com/nakamasato/tfreview/internal/coverage"
	"github.com/nakamasato/tfreview/internal/prrank"
	"github.com/spf13/cobra"
)

func newCoverageCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "coverage ROOT...",
		Short: "Count the resource types the given root modules plan (TSV: count, type, roots)",
		Long: "Count the resource types CI plans for each root module: the .tf files in the root plus every local module it calls.\n" +
			"Module sources that are not local paths (git URLs, registry addresses) are not followed and are listed on stderr;\n" +
			"run the command on such a module's directory to include its types.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, roots []string) error {
			res, err := coverage.Scan(roots)
			if err != nil {
				return err
			}
			for _, s := range res.Skipped {
				cmd.PrintErrf("skipped non-local module source %q in %s\n", s.Source, s.Dir)
			}
			for _, r := range res.Rows {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%d\t%s\t%s\n", r.Count, r.Type, strings.Join(r.Roots, ",")); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func newRankPRsCmd() *cobra.Command {
	var repo, applyCheck string
	var maxPRs int
	cmd := &cobra.Command{
		Use:   "rank-prs",
		Short: "Rank a repository's pull requests by review signal (TSV, highest score first)",
		Long: "Scan the newest pull requests and score the ones that carry review knowledge: a failed apply check on the merge commit,\n" +
			"reverts, fix-ups, abandoned PRs, review threads and comment volume.\n" +
			"Columns: score, number, state, apply, comments, threads, commits, author, title, top-dirs.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := githubClient(repo)
			if err != nil {
				return err
			}
			rows, err := prrank.Rank(cmd.Context(), client, prrank.Options{
				ApplyCheck: applyCheck,
				Max:        maxPRs,
				Progress:   func(n int) { cmd.PrintErrf("fetched %d PRs\n", n) },
			})
			if err != nil {
				return err
			}
			for _, r := range rows {
				apply := "-"
				if r.ApplyFailed {
					apply = "apply-failed"
				}
				author := r.Author
				if author == "" {
					author = "-"
				}
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%d\t%d\t%s\t%s\t%d\t%d\t%d\t%s\t%s\t%s\n",
					r.Score, r.Number, r.State, apply, r.Comments, r.Threads, r.Commits,
					author, strings.ReplaceAll(r.Title, "\t", " "), strings.Join(r.TopDirs, ",")); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "owner/name (default: GITHUB_REPOSITORY, then the git origin remote)")
	cmd.Flags().StringVar(&applyCheck, "apply-check", "apply", "regular expression matched against check run names on the merge commit")
	cmd.Flags().IntVar(&maxPRs, "max", 1000, "how many of the newest PRs to scan")
	return cmd
}
