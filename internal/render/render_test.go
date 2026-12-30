package render

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nakamasato/tfreview/internal/config"
	"github.com/nakamasato/tfreview/internal/judge"
	"github.com/nakamasato/tfreview/internal/llm"
	"github.com/nakamasato/tfreview/internal/model"
	"github.com/nakamasato/tfreview/internal/plan"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "update golden files")

const cfgYAML = `
aspects:
  - id: destruction
    title: Destruction / downtime
    checks:
      - {id: delete-or-replace, severity: critical, match: {actions: [delete]}, verdict_on_match: ask, instructions: q}
      - {id: shared, severity: critical, match: {targets: [shared]}, verdict_on_match: unverifiable}
  - id: exposure
    title: Permissions / exposure
    checks:
      - {id: sg-open, severity: high, instructions: q}
`

func fixture(t *testing.T, lang string) (*config.Config, *judge.Output, Meta) {
	t.Helper()
	c, err := config.Parse([]byte("language: " + lang + "\n" + cfgYAML))
	require.NoError(t, err)
	out := &judge.Output{
		Verdicts: map[string]model.Verdict{
			"delete-or-replace": {CheckID: "delete-or-replace", Kind: model.VerdictHit, Reason: "aws_db_instance.main is deleted | replaced", Source: model.SourceLLM},
			"shared":            {CheckID: "shared", Kind: model.VerdictMiss, Reason: "no resource matched", Source: model.SourceRule},
			"sg-open":           {CheckID: "sg-open", Kind: model.VerdictMiss, Reason: "no security group\nchanged", Source: model.SourceLLM},
		},
		Unevaluated: map[string]bool{},
		Targets: []judge.TargetOutcome{
			{Target: "prd", Counts: plan.Counts{Destroy: 1}},
			{Target: "dev", Counts: plan.Counts{Add: 1}, Reused: true},
		},
		Usage: llm.Usage{Calls: 2, InputTokens: 2000, OutputTokens: 200},
	}
	meta := Meta{HeadSHA: "abc1234def5678", JudgedAt: "2026-09-02T00:00:00Z", Repo: "o/r", ConfigPath: ".tfreview.yaml", Model: "claude-opus-5", Pricing: llm.DefaultPricing}
	return c, out, meta
}

func TestBuild(t *testing.T) {
	c, out, meta := fixture(t, "en")
	r := Build(c, out, meta)
	require.Equal(t, model.SeverityCritical, r.Score)
	require.Equal(t, model.SeverityNone, r.RuleScore)
	require.False(t, r.Incomplete)
	require.Equal(t, "tfreview:critical", r.Label)
	require.Len(t, r.Categories, 2)
	require.Equal(t, 1, r.Categories[0].Hits)
	require.Equal(t, 2, r.Categories[0].Total)
	require.Equal(t, model.SeverityCritical, r.Categories[0].Score)
	require.Equal(t, model.SeverityNone, r.Categories[1].Score)
	require.InDelta(t, 0.015, r.CostUSD, 1e-9)
}

func TestBuildIncomplete(t *testing.T) {
	c, out, meta := fixture(t, "en")
	out.Unevaluated["sg-open"] = true
	out.Verdicts["sg-open"] = model.Verdict{CheckID: "sg-open", Kind: model.VerdictSkipped, Reason: "LLM judgement failed", Source: model.SourceLLM}
	r := Build(c, out, meta)
	require.True(t, r.Incomplete)
	require.Equal(t, "tfreview:unknown", r.Label)
	require.Equal(t, []string{"sg-open"}, r.Unevaluated)
	body := Comment(r)
	require.Contains(t, body, "incomplete")
	require.Contains(t, body, "sg-open")
	require.Contains(t, body, "img.shields.io/badge/risk-incomplete-0075CA")
	require.NotContains(t, body, "badge/risk-critical")
}

func TestCommentIncompleteWithoutUnevaluated(t *testing.T) {
	r := &Result{
		Score: model.SeverityNone, Incomplete: true, Label: "tfreview:unknown",
		Language: "en", Unevaluated: []string{}, Targets: []TargetResult{}, Categories: []CategoryResult{},
		HeadSHA: "abc1234", JudgedAt: "2026-09-02T00:00:00Z",
	}
	body := Comment(r)
	require.Contains(t, body, "## 🔵 Risk: incomplete\n\n")
	require.NotContains(t, body, "incomplete ()")
}

func TestCellEscapesMarkerLikeReason(t *testing.T) {
	c, out, meta := fixture(t, "en")
	out.Verdicts["sg-open"] = model.Verdict{
		CheckID: "sg-open", Kind: model.VerdictHit, Source: model.SourceLLM,
		Reason: "quoting plan output that contains " + Begin + " and " + End + " literally",
	}
	body := Comment(Build(c, out, meta))

	// Begin/End must still appear exactly once each, at the real header and footer.
	require.Equal(t, 1, strings.Count(body, Begin))
	require.Equal(t, 1, strings.Count(body, End))
	require.True(t, strings.HasPrefix(body, Begin+"\n"))
	require.True(t, strings.HasSuffix(body, End+"\n"))

	// StripBlock must still remove exactly the intended header-to-footer block.
	stripped := StripBlock(body)
	require.NotContains(t, stripped, Begin)
	require.NotContains(t, stripped, End)
	require.Empty(t, strings.TrimSpace(stripped))
}

// The marker string can also reach the comment body through PR-controlled
// config/plan data, not just an LLM-generated Reason: a .tfreview.yaml category
// title or check ID, or a plan/artifact-derived target name. Escaping must apply
// to the whole body (see wrap), not only to Reason.
func TestCommentEscapesMarkerLikeConfigAndTargetData(t *testing.T) {
	r := &Result{
		Score: model.SeverityCritical, Label: "tfreview:critical", Language: "en",
		Unevaluated: []string{End}, HeadSHA: "abc1234", JudgedAt: "2026-09-02T00:00:00Z",
		Categories: []CategoryResult{{
			ID: "cat", Title: "cat " + End, Score: model.SeverityCritical, Hits: 1, Total: 1,
			Checks: []CheckResult{{ID: "check " + End, Level: model.SeverityCritical, Verdict: model.VerdictHit, Reason: "ok", Source: model.SourceRule}},
		}},
		Targets: []TargetResult{{Target: "prd " + End}},
	}
	body := Comment(r)

	require.Equal(t, 1, strings.Count(body, Begin))
	require.Equal(t, 1, strings.Count(body, End))
	require.True(t, strings.HasPrefix(body, Begin+"\n"))
	require.True(t, strings.HasSuffix(body, End+"\n"))

	stripped := StripBlock(body)
	require.NotContains(t, stripped, Begin)
	require.NotContains(t, stripped, End)
	require.Empty(t, strings.TrimSpace(stripped))
}

func TestCommentGolden(t *testing.T) {
	for _, lang := range []string{"en", "ja"} {
		t.Run(lang, func(t *testing.T) {
			c, out, meta := fixture(t, lang)
			got := Comment(Build(c, out, meta))
			path := filepath.Join("..", "..", "testdata", "golden", "comment-basic-"+lang+".md")
			if *update {
				require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
			}
			want, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, string(want), got)
		})
	}
}

func TestCommentStructure(t *testing.T) {
	c, out, meta := fixture(t, "en")
	body := Comment(Build(c, out, meta))
	require.True(t, len(body) > 0)
	require.Contains(t, body, Begin)
	require.Contains(t, body, End)
	require.Contains(t, body, "## 🔴 Risk: critical\n")
	require.Contains(t, body, "img.shields.io/badge/risk-critical-B60205")
	require.Contains(t, body, `<relative-time datetime="2026-09-02T00:00:00Z">`)
	require.Contains(t, body, "https://github.com/o/r/commit/abc1234def5678")
	require.Contains(t, body, "https://github.com/o/r/blob/abc1234def5678/.tfreview.yaml")
	require.Contains(t, body, "🤖 hit")
	require.Contains(t, body, "🔧 miss")
	require.Contains(t, body, `deleted \| replaced`)
	require.NotContains(t, body, "group\nchanged")
	require.Contains(t, body, "| dev | 1 | 0 | 0 | 0 | 0 | reused |")
	require.Contains(t, body, "2 calls")
	require.Contains(t, body, "$0.0150")
}

func TestCommentNoPlansAndNoChanges(t *testing.T) {
	c, _, meta := fixture(t, "en")
	r := Build(c, &judge.Output{NoPlans: true, Verdicts: map[string]model.Verdict{}, Unevaluated: map[string]bool{}}, meta)
	require.Equal(t, "tfreview:none", r.Label)
	require.Contains(t, Comment(r), "No plan was provided")
	require.NotContains(t, Comment(r), "| Category |")

	r = Build(c, &judge.Output{NoChanges: true, Verdicts: map[string]model.Verdict{}, Unevaluated: map[string]bool{}, Targets: []judge.TargetOutcome{{Target: "prd"}}}, meta)
	require.Contains(t, Comment(r), "No changes")
	require.Contains(t, Comment(r), "| prd |")
	require.NotContains(t, Comment(r), "calls")
}

func TestCommentWithoutRepoHasNoLinks(t *testing.T) {
	c, out, meta := fixture(t, "en")
	meta.Repo = ""
	meta.ConfigPath = ""
	body := Comment(Build(c, out, meta))
	require.NotContains(t, body, "https://github.com")
	require.Contains(t, body, "abc1234")
}

func TestStripBlock(t *testing.T) {
	body := "intro\n" + Begin + "\nold\n" + End + "\noutro"
	require.Equal(t, "intro\n\noutro", StripBlock(body))
	require.Equal(t, "plain", StripBlock("plain"))
}

func TestLabelColor(t *testing.T) {
	require.Equal(t, "0E8A16", LabelColor("tfreview:none"))
	require.Equal(t, "B60205", LabelColor("tfreview:critical"))
	require.Equal(t, "0075CA", LabelColor("tfreview:unknown"))
	require.Equal(t, "0075CA", LabelColor("weird"))
}

func TestResultSaveLoad(t *testing.T) {
	c, out, meta := fixture(t, "en")
	r := Build(c, out, meta)
	p := filepath.Join(t.TempDir(), "result.json")
	require.NoError(t, SaveResult(r, p))
	got, err := LoadResult(p)
	require.NoError(t, err)
	require.Equal(t, r, got)
}

func TestBuildCarriesScore(t *testing.T) {
	c, out, meta := fixture(t, "en")
	out.Verdicts["sg-open"] = model.Verdict{
		CheckID: "sg-open", Kind: model.VerdictUnverifiable, Source: model.SourceLLM,
		Reason: "needs a closer look", Score: 0.41, Resources: []string{"aws_security_group.web"},
	}
	r := Build(c, out, meta)
	got := r.Categories[1].Checks[0]
	require.Equal(t, 0.41, got.Score)
	require.Equal(t, []string{"aws_security_group.web"}, got.Resources)

	// A prose judge sets neither, and the fields stay out of the JSON rather than
	// reading as a score of zero.
	b, err := json.Marshal(r.Categories[0].Checks[0])
	require.NoError(t, err)
	require.NotContains(t, string(b), `"score"`)
	require.NotContains(t, string(b), `"resources"`)
}

func TestBuildPricesEachPassAtItsOwnRate(t *testing.T) {
	c, out, meta := fixture(t, "en")
	out.Usage = llm.Usage{Calls: 7, InputTokens: 1_000_000}
	out.DeepUsage = llm.Usage{Calls: 4, InputTokens: 1_000_000, OutputTokens: 1_000_000}
	meta.Model, meta.Pricing = "jev-latest", llm.DefaultPricingFor("jev")
	meta.DeepModel, meta.DeepPricing = "claude-opus-5", llm.DefaultPricing

	r := Build(c, out, meta)
	// 1M input at 0.042, plus 1M input at 5.00 and 1M output at 25.00.
	require.InDelta(t, 0.042+5.00+25.00, r.CostUSD, 1e-9)

	body := Comment(r)
	require.Contains(t, body, "**jev-latest**: 7 calls")
	require.Contains(t, body, "**claude-opus-5**: 4 calls")
}

func TestFooterOmitsAnAbsentSecondPass(t *testing.T) {
	c, out, meta := fixture(t, "en")
	body := Comment(Build(c, out, meta))
	footer := body[strings.Index(body, "<sub>"):]
	require.Equal(t, 1, strings.Count(footer, " calls "), footer)
}

func TestApproveBody(t *testing.T) {
	r := &Result{
		Categories: []CategoryResult{{Checks: make([]CheckResult, 3)}, {Checks: make([]CheckResult, 2)}},
		Targets: []TargetResult{
			{Target: "prod", Counts: plan.Counts{Add: 2, Change: 1}},
			{Target: "stg", Counts: plan.Counts{Add: 1}},
		},
	}
	got, err := RenderApprove(r, "")
	require.NoError(t, err)
	require.Equal(t, "🟢 tfreview: no risk found\n\n5 checks across 2 targets (3 to add, 1 to change) matched no risk criteria. Details are in the tfreview comment.", got)

	got, err = RenderApprove(&Result{NoChanges: true}, "")
	require.NoError(t, err)
	require.Contains(t, got, "No changes in any target")
}

func TestRenderCommentCustomTemplate(t *testing.T) {
	c, out, meta := fixture(t, "en")
	r := Build(c, out, meta)
	body, err := RenderComment(r, "Risk is {{.Score}} ({{plural (len .Targets) \"target\"}})\n{{.CheckTable}}<!-- tfreview:end -->")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(body, Begin+"\n"))
	require.True(t, strings.HasSuffix(body, End+"\n"))
	require.Contains(t, body, "Risk is critical (2 targets)")
	require.Contains(t, body, "| delete-or-replace |")
	// A marker the template writes itself must not close the block early.
	require.Equal(t, 1, strings.Count(body, End))
}

func TestRenderTemplateErrors(t *testing.T) {
	c, out, meta := fixture(t, "en")
	r := Build(c, out, meta)
	for name, src := range map[string]string{"parse": "{{", "unknown field": "{{.Nope}}"} {
		_, err := RenderComment(r, src)
		require.ErrorContains(t, err, "comment template", name)
		_, err = RenderApprove(r, src)
		require.ErrorContains(t, err, "approve template", name)
	}
}

func TestRenderApproveCustomTemplate(t *testing.T) {
	r := &Result{HeadSHA: "abc", Targets: []TargetResult{{Target: "prod"}}}
	got, err := RenderApprove(r, "reviewed {{.HeadSHA}} in {{len .Targets}} target\n")
	require.NoError(t, err)
	require.Equal(t, "reviewed abc in 1 target", got)
}

// Templates come from the PR branch, so rendering must not be able to write
// files or change the result it renders.
func TestTemplateCannotHaveSideEffects(t *testing.T) {
	c, out, meta := fixture(t, "en")
	r := Build(c, out, meta)
	target := filepath.Join(t.TempDir(), "pwned.json")

	_, err := RenderComment(r, "{{.Save \""+filepath.ToSlash(target)+"\"}}")
	require.Error(t, err)
	_, err = RenderApprove(r, "{{.Save \""+filepath.ToSlash(target)+"\"}}")
	require.Error(t, err)
	require.NoFileExists(t, target)

	// text/template refuses methods without a return value, which is what keeps
	// a mutator such as llm.Usage.Add out of reach.
	before := r.Usage
	_, err = RenderComment(r, "{{.Usage.Add .Usage}}")
	require.Error(t, err)
	require.Equal(t, before, r.Usage)
}
