// Package prrank ranks a repository's pull requests by how likely they carry review knowledge:
// failed applies, reverts, fix-ups, abandoned PRs and heavy review discussion.
package prrank

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/nakamasato/tfreview/internal/github"
)

// pageSize is what GitHub's GraphQL resource limit tolerates for this query: each page asks
// for 100 files and nested check runs per PR, and 50 PRs per page is rejected on large
// repositories.
const pageSize = 25

const query = `
query($owner: String!, $name: String!, $first: Int!, $endCursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequests(first: $first, after: $endCursor, orderBy: {field: CREATED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number title state
        author { login }
        comments { totalCount }
        reviewThreads { totalCount }
        commits { totalCount }
        files(first: 100) { nodes { path } }
        mergeCommit {
          checkSuites(first: 20) {
            nodes { checkRuns(first: 20) { nodes { name conclusion } } }
          }
        }
      }
    }
  }
}`

type page struct {
	Repository struct {
		PullRequests struct {
			PageInfo struct {
				HasNextPage bool
				EndCursor   string
			}
			Nodes []node
		}
	}
}

type node struct {
	Number                           int
	Title                            string
	State                            string
	Author                           *struct{ Login string }
	Comments, ReviewThreads, Commits struct{ TotalCount int }
	Files                            struct{ Nodes []struct{ Path string } }
	MergeCommit                      *struct {
		CheckSuites struct {
			Nodes []struct {
				CheckRuns struct {
					Nodes []struct{ Name, Conclusion string }
				}
			}
		}
	}
}

// Row is one scored pull request.
type Row struct {
	Score       int
	Number      int
	State       string
	ApplyFailed bool
	Comments    int
	Threads     int
	Commits     int
	Author      string
	Title       string
	TopDirs     []string
}

var (
	botRe    = regexp.MustCompile(`(?i)\[bot\]$|^renovate|^dependabot`)
	revertRe = regexp.MustCompile(`(?i)^revert|\brevert`)
	fixupRe  = regexp.MustCompile(`(?i)\bfix|follow.?up|hotfix|#[0-9]+`)
)

// Options: ApplyCheck is matched (case-insensitively) against check run names on the merge
// commit; Max is how many of the newest PRs to scan; Progress, if set, gets the number of PRs
// fetched so far after each page.
type Options struct {
	ApplyCheck string
	Max        int
	Progress   func(fetched int)
}

// Rank scans the newest PRs of c.Repo and returns the ones with a score above zero, highest
// first. A dependency bot PR is kept only when it failed apply or was reverted.
func Rank(ctx context.Context, c *github.Client, opt Options) ([]Row, error) {
	applyRe, err := regexp.Compile("(?i)" + opt.ApplyCheck)
	if err != nil {
		return nil, fmt.Errorf("apply check pattern: %w", err)
	}
	owner, name, ok := strings.Cut(c.Repo, "/")
	if !ok {
		return nil, fmt.Errorf("repo %q is not owner/name", c.Repo)
	}

	var nodes []node
	cursor := ""
	for len(nodes) < opt.Max {
		vars := map[string]any{"owner": owner, "name": name, "first": pageSize, "endCursor": nil}
		if cursor != "" {
			vars["endCursor"] = cursor
		}
		var p page
		if err := c.GraphQL(ctx, query, vars, &p); err != nil {
			return nil, err
		}
		prs := p.Repository.PullRequests
		nodes = append(nodes, prs.Nodes...)
		if opt.Progress != nil {
			opt.Progress(len(nodes))
		}
		if !prs.PageInfo.HasNextPage {
			break
		}
		cursor = prs.PageInfo.EndCursor
	}
	if len(nodes) > opt.Max {
		nodes = nodes[:opt.Max]
	}

	var rows []Row
	for _, n := range nodes {
		if r, ok := score(n, applyRe); ok {
			rows = append(rows, r)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Score != rows[j].Score {
			return rows[i].Score > rows[j].Score
		}
		return rows[i].Number > rows[j].Number
	})
	return rows, nil
}

func score(n node, applyRe *regexp.Regexp) (Row, bool) {
	author := ""
	if n.Author != nil {
		author = n.Author.Login
	}
	failed := false
	if n.MergeCommit != nil {
		for _, s := range n.MergeCommit.CheckSuites.Nodes {
			for _, r := range s.CheckRuns.Nodes {
				if r.Conclusion == "FAILURE" && applyRe.MatchString(r.Name) {
					failed = true
				}
			}
		}
	}
	revert := revertRe.MatchString(n.Title)
	fixup := fixupRe.MatchString(n.Title)

	s := 0
	if failed {
		s += 5
	}
	if revert {
		s += 4
	} else if fixup {
		s += 2
	}
	if n.State == "CLOSED" && n.Comments.TotalCount > 0 {
		s += 2
	}
	s += min(n.ReviewThreads.TotalCount, 3)
	s += min(n.Comments.TotalCount/3, 3)
	if n.Commits.TotalCount > 3 {
		s++
	}
	if botRe.MatchString(author) && !failed && !revert {
		return Row{}, false
	}
	if s <= 0 {
		return Row{}, false
	}

	dirs := map[string]bool{}
	for _, f := range n.Files.Nodes {
		parts := strings.Split(f.Path, "/")
		dirs[strings.Join(parts[:min(len(parts), 2)], "/")] = true
	}
	top := make([]string, 0, len(dirs))
	for d := range dirs {
		top = append(top, d)
	}
	sort.Strings(top)
	return Row{
		Score: s, Number: n.Number, State: n.State, ApplyFailed: failed,
		Comments: n.Comments.TotalCount, Threads: n.ReviewThreads.TotalCount, Commits: n.Commits.TotalCount,
		Author: author, Title: n.Title, TopDirs: top,
	}, true
}
