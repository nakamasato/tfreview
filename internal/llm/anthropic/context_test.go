package anthropic

import (
	"strings"
	"testing"

	"github.com/nakamasato/tfreview/internal/llm"
	"github.com/nakamasato/tfreview/internal/model"
	"github.com/nakamasato/tfreview/internal/plan"
	"github.com/stretchr/testify/require"
)

func TestBuildUserSendsSharedContextFileOnce(t *testing.T) {
	f := []model.ContextFile{{Path: "rules.md", Body: "rule one"}}
	got := BuildUser(llm.Request{Plan: &plan.Plan{Target: "t"}, Checks: []model.Check{
		{ID: "a", Instructions: "x", Context: f}, {ID: "b", Instructions: "y", Context: f},
	}}, "{}")
	require.Equal(t, 1, strings.Count(got, "rule one"))
	require.Equal(t, 2, strings.Count(got, "context file: `rules.md`"))
}
