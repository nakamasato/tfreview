// Package render converts judge output into result.json and a PR comment.
package render

import (
	"encoding/json"
	"os"
	"sort"

	"github.com/nakamasato/tfreview/internal/config"
	"github.com/nakamasato/tfreview/internal/judge"
	"github.com/nakamasato/tfreview/internal/llm"
	"github.com/nakamasato/tfreview/internal/model"
	"github.com/nakamasato/tfreview/internal/plan"
)

type CheckResult struct {
	ID      string            `json:"id"`
	Level   model.Severity    `json:"level"`
	Verdict model.VerdictKind `json:"verdict"`
	Reason  string            `json:"reason"`
	Source  model.Source      `json:"source"`
	// Score and Resources are set only by a scoring judge. They are what eval reads to
	// calibrate the thresholds, so they are published rather than left in state.
	Score          float64               `json:"score,omitempty"`
	Resources      []string              `json:"resources,omitempty"`
	ResourceScores []model.ResourceScore `json:"resource_scores,omitempty"`
}

type CategoryResult struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Score  model.Severity `json:"score"`
	Hits   int            `json:"hits"`
	Total  int            `json:"total"`
	Checks []CheckResult  `json:"checks"`
}

type TargetResult struct {
	Target string      `json:"target"`
	Counts plan.Counts `json:"counts"`
	Reused bool        `json:"reused"`
}

type PhaseCheck struct {
	ID             string                `json:"id"`
	Verdict        model.VerdictKind     `json:"verdict"`
	Score          float64               `json:"score,omitempty"`
	Resources      []string              `json:"resources,omitempty"`
	ResourceScores []model.ResourceScore `json:"resource_scores,omitempty"`
	Reason         string                `json:"reason"`
}

// Clear reports a fully evaluated review with no finding at all; only then is
// it safe to approve automatically.
func (r *Result) Clear() bool {
	return r.Score == model.SeverityNone && !r.Incomplete && !r.NoPlans
}

type Result struct {
	Score       model.Severity   `json:"score"`
	RuleScore   model.Severity   `json:"rule_score"`
	Incomplete  bool             `json:"incomplete"`
	Label       string           `json:"label"`
	HeadSHA     string           `json:"head_sha"`
	JudgedAt    string           `json:"judged_at"`
	Repo        string           `json:"repo"`
	ConfigPath  string           `json:"config_path"`
	Language    string           `json:"language"`
	Model       string           `json:"model"`
	Provider    string           `json:"provider"`
	NoPlans     bool             `json:"no_plans"`
	NoChanges   bool             `json:"no_changes"`
	Categories  []CategoryResult `json:"categories"`
	Targets     []TargetResult   `json:"targets"`
	Unevaluated []string         `json:"unevaluated"`
	Usage       llm.Usage        `json:"usage"`
	// DeepModel and DeepUsage are the second pass. CostUSD covers both.
	DeepModel        string       `json:"deep_model,omitempty"`
	DeepUsage        llm.Usage    `json:"deep_usage"`
	DeepEnabled      bool         `json:"deep_enabled,omitempty"`
	DeepCostUSD      float64      `json:"deep_cost_usd,omitempty"`
	JevHitThreshold  float64      `json:"jev_hit_threshold,omitempty"`
	JevMissThreshold float64      `json:"jev_miss_threshold,omitempty"`
	PrimaryChecks    []PhaseCheck `json:"primary_checks"`
	DeepChecks       []PhaseCheck `json:"deep_checks"`
	CostUSD          float64      `json:"cost_usd"`
}

type Meta struct {
	HeadSHA          string
	JudgedAt         string
	Repo             string
	ConfigPath       string
	Model            string
	Provider         string
	Pricing          llm.Pricing
	DeepModel        string
	DeepEnabled      bool
	DeepPricing      llm.Pricing
	JevHitThreshold  float64
	JevMissThreshold float64
}

func Build(cfg *config.Config, out *judge.Output, meta Meta) *Result {
	r := &Result{
		HeadSHA: meta.HeadSHA, JudgedAt: meta.JudgedAt, Repo: meta.Repo, ConfigPath: meta.ConfigPath,
		Language: cfg.Language, Model: meta.Model, Provider: meta.Provider, NoPlans: out.NoPlans, NoChanges: out.NoChanges,
		Usage: out.Usage, Unevaluated: []string{}, Targets: []TargetResult{}, Categories: []CategoryResult{},
		DeepEnabled:     meta.DeepEnabled,
		JevHitThreshold: meta.JevHitThreshold, JevMissThreshold: meta.JevMissThreshold,
	}
	r.PrimaryChecks = phaseChecks(out.PhaseVerdicts["primary"])
	r.DeepChecks = phaseChecks(out.PhaseVerdicts["deep"])
	r.CostUSD = out.Usage.Cost(meta.Pricing)
	if meta.DeepEnabled {
		r.DeepModel = meta.DeepModel
	}
	if out.DeepUsage.Calls > 0 {
		r.DeepModel = meta.DeepModel
		r.DeepUsage = out.DeepUsage
		r.DeepCostUSD = out.DeepUsage.Cost(meta.DeepPricing)
		r.CostUSD += r.DeepCostUSD
	}
	for _, t := range out.Targets {
		r.Targets = append(r.Targets, TargetResult{Target: t.Target, Counts: t.Counts, Reused: t.Reused})
	}
	for id := range out.Unevaluated {
		r.Unevaluated = append(r.Unevaluated, id)
	}
	sort.Strings(r.Unevaluated)

	for _, asp := range cfg.Aspects {
		cr := CategoryResult{ID: asp.ID, Title: asp.Title, Score: judge.AspectScore(asp, out.Verdicts), Total: len(asp.Checks), Checks: []CheckResult{}}
		for _, ck := range asp.Checks {
			v, ok := out.Verdicts[ck.ID]
			if !ok {
				v = model.Verdict{CheckID: ck.ID, Kind: model.VerdictSkipped, Reason: "not evaluated", Source: model.SourceLLM}
			}
			if v.Kind == model.VerdictHit || v.Kind == model.VerdictUnverifiable {
				cr.Hits++
			}
			cr.Checks = append(cr.Checks, CheckResult{ID: ck.ID, Level: ck.Severity, Verdict: v.Kind, Reason: v.Reason, Source: v.Source, Score: v.Score, Resources: v.Resources, ResourceScores: v.ResourceScores})
		}
		r.Categories = append(r.Categories, cr)
	}

	r.Score = judge.Score(cfg, out.Verdicts)
	r.RuleScore = judge.RuleScore(cfg, out.Verdicts)
	r.Incomplete = !out.NoPlans && !out.NoChanges && judge.IsIncomplete(out.Verdicts, out.Unevaluated)
	if r.Incomplete {
		r.Label = "tfreview:unknown"
	} else {
		r.Label = "tfreview:" + string(r.Score)
	}
	return r
}

func phaseChecks(verdicts map[string]model.Verdict) []PhaseCheck {
	ids := make([]string, 0, len(verdicts))
	for id := range verdicts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	checks := make([]PhaseCheck, 0, len(ids))
	for _, id := range ids {
		v := verdicts[id]
		checks = append(checks, PhaseCheck{ID: id, Verdict: v.Kind, Score: v.Score, Resources: v.Resources, ResourceScores: v.ResourceScores, Reason: v.Reason})
	}
	return checks
}

// SaveResult is a function, not a method, on purpose: methods of Result are
// reachable from user templates, and writing a file must not be among them.
func SaveResult(r *Result, path string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func LoadResult(path string) (*Result, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Result
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

var labelColors = map[string]string{
	"tfreview:none":     "0E8A16",
	"tfreview:medium":   "FBCA04",
	"tfreview:high":     "D93F0B",
	"tfreview:critical": "B60205",
	"tfreview:unknown":  "0075CA",
}

func LabelColor(label string) string {
	if c, ok := labelColors[label]; ok {
		return c
	}
	return labelColors["tfreview:unknown"]
}
