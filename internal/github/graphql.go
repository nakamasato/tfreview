package github

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// GraphQL runs a query against the GraphQL endpoint and decodes `data` into out.
// GitHub reports query failures (resource limits, bad fields) as HTTP 200 with an `errors`
// array, which `do` would accept as success, so they are turned into an error here.
func (c *Client) GraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	in := map[string]any{"query": query, "variables": vars}
	if err := c.do(ctx, "POST", "/graphql", in, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, len(resp.Errors))
		for i, e := range resp.Errors {
			msgs[i] = e.Message
		}
		return fmt.Errorf("github graphql: %s", strings.Join(msgs, "; "))
	}
	if out == nil || len(resp.Data) == 0 {
		return nil
	}
	return json.Unmarshal(resp.Data, out)
}
