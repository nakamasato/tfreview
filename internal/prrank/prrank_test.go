package prrank

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nakamasato/tfreview/internal/github"
	"github.com/stretchr/testify/require"
)

const page1 = `{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[
 {"number":5,"title":"Revert \"add bucket\"","state":"MERGED","author":{"login":"alice"},
  "comments":{"totalCount":0},"reviewThreads":{"totalCount":0},"commits":{"totalCount":1},
  "files":{"nodes":[{"path":"gcp/prd/main.tf"},{"path":"gcp/prd/mod/a.tf"},{"path":"README.md"}]},"mergeCommit":null},
 {"number":4,"title":"bump provider","state":"MERGED","author":{"login":"renovate[bot]"},
  "comments":{"totalCount":9},"reviewThreads":{"totalCount":0},"commits":{"totalCount":1},
  "files":{"nodes":[]},"mergeCommit":{"checkSuites":{"nodes":[{"checkRuns":{"nodes":[{"name":"plan","conclusion":"SUCCESS"}]}}]}}}
]}}}}`

const page2 = `{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
 {"number":3,"title":"add queue","state":"MERGED","author":{"login":"bob"},
  "comments":{"totalCount":0},"reviewThreads":{"totalCount":0},"commits":{"totalCount":1},
  "files":{"nodes":[{"path":"aws/x.tf"}]},
  "mergeCommit":{"checkSuites":{"nodes":[{"checkRuns":{"nodes":[{"name":"Terraform Apply","conclusion":"FAILURE"},{"name":"lint","conclusion":"FAILURE"}]}}]}}},
 {"number":2,"title":"tweak","state":"MERGED","author":null,
  "comments":{"totalCount":0},"reviewThreads":{"totalCount":0},"commits":{"totalCount":1},
  "files":{"nodes":[]},"mergeCommit":null}
]}}}}`

func newClient(t *testing.T, handler http.HandlerFunc) *github.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := github.New("o/r", "tok")
	c.BaseURL = srv.URL
	return c
}

func TestRank(t *testing.T) {
	var cursors []any
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/graphql", r.URL.Path)
		b, _ := io.ReadAll(r.Body)
		var in struct {
			Query     string
			Variables map[string]any
		}
		require.NoError(t, json.Unmarshal(b, &in))
		require.EqualValues(t, 25, in.Variables["first"])
		require.Equal(t, "o", in.Variables["owner"])
		cursors = append(cursors, in.Variables["endCursor"])
		if in.Variables["endCursor"] == nil {
			_, _ = w.Write([]byte(page1))
			return
		}
		_, _ = w.Write([]byte(page2))
	})
	var progress []int
	rows, err := Rank(context.Background(), c, Options{ApplyCheck: "apply", Max: 100, Progress: func(n int) { progress = append(progress, n) }})
	require.NoError(t, err)

	require.Equal(t, []any{nil, "c1"}, cursors)
	require.Equal(t, []int{2, 4}, progress)
	// #3: apply failed (+5). #5: revert (+4). #4: bot, no failure -> dropped. #2: score 0 -> dropped.
	require.Len(t, rows, 2)
	require.Equal(t, 3, rows[0].Number)
	require.Equal(t, 5, rows[0].Score)
	require.True(t, rows[0].ApplyFailed)
	require.Equal(t, 5, rows[1].Number)
	require.Equal(t, 4, rows[1].Score)
	require.Equal(t, []string{"README.md", "gcp/prd"}, rows[1].TopDirs)
}

func TestRankMaxTruncates(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(page1)) })
	rows, err := Rank(context.Background(), c, Options{ApplyCheck: "apply", Max: 1})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 5, rows[0].Number)
}

func TestRankSurfacesGraphQLErrors(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[{"message":"Resource limits for this query exceeded."}]}`))
	})
	_, err := Rank(context.Background(), c, Options{ApplyCheck: "apply", Max: 10})
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "Resource limits"))
}
