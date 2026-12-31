package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/nakamasato/tfreview/internal/config"
	"github.com/nakamasato/tfreview/internal/llm"
	"github.com/nakamasato/tfreview/internal/llm/anthropic"
	"github.com/nakamasato/tfreview/internal/llm/claudecli"
	"github.com/nakamasato/tfreview/internal/llm/deepdive"
	"github.com/nakamasato/tfreview/internal/llm/jev"
	"github.com/nakamasato/tfreview/internal/llm/mock"
	"github.com/nakamasato/tfreview/internal/model"
)

func newProvider(cfg *config.Config) (llm.Provider, error) {
	phase := cfg.LLM.LightCheck
	switch phase.Provider {
	case "anthropic":
		return anthropic.New(anthropic.Options{Model: phase.Model, MaxPlanChars: cfg.LLM.MaxPlanChars, MaxTokens: cfg.LLM.MaxTokens, APIKey: os.Getenv("ANTHROPIC_API_KEY")}), nil
	case "claude-cli":
		return claudecli.New(claudecli.Options{Model: phase.Model, MaxPlanChars: cfg.LLM.MaxPlanChars}), nil
	case "jev":
		j := cfg.LLM.Jev
		return jev.NewProvider(jev.ProviderOptions{
			Options:       jev.Options{APIKey: os.Getenv("TYPESAFE_API_KEY"), Model: phase.Model},
			HitThreshold:  j.HitThreshold,
			MissThreshold: j.MissThreshold,
			MaxValueChars: j.MaxValueChars,
			Concurrency:   j.Concurrency,
		}), nil
	case "mock":
		// mock returns fixed verdicts without calling any LLM; gating it behind an
		// explicit opt-in keeps a config typo (or a copied test config) from
		// silently producing fake verdicts in a real run.
		if os.Getenv("TFREVIEW_ALLOW_MOCK") != "1" {
			return nil, fmt.Errorf("llm.light_check.provider mock requires TFREVIEW_ALLOW_MOCK=1")
		}
		return mockFromEnv()
	}
	return nil, fmt.Errorf("unsupported light-check provider %q", phase.Provider)
}

// newDeepProvider builds the second pass, or nil when none is configured. It is handed
// a scoring client so its own propositions get a calibrated probability rather than the
// agent's impression of one.
func newDeepProvider(cfg *config.Config) (llm.Provider, error) {
	phase := cfg.LLM.DeepCheck
	if phase.Provider == "" {
		return nil, nil
	}
	if phase.Provider != "anthropic" {
		return nil, fmt.Errorf("unsupported llm.deep_check.provider %q", phase.Provider)
	}
	var scorer *jev.Client
	if key := os.Getenv("TYPESAFE_API_KEY"); key != "" {
		scorer = jev.New(jev.Options{APIKey: key, Model: cfg.LLM.Jev.Model})
	}
	return deepdive.New(deepdive.Options{
		Model:         phase.Model,
		APIKey:        os.Getenv("ANTHROPIC_API_KEY"),
		MaxValueChars: cfg.LLM.Jev.MaxValueChars,
		Checkpoints:   cfg.Checkpoints,
		Scorer:        scorer,
	}), nil
}

// newReader builds the judge for checks with context files, or nil when the light check
// reads them itself. Jev answers with a score alone, so without a deep check such a check
// would be scored as if its documents did not exist; that is refused rather than reported.
func newReader(cfg *config.Config) (llm.Provider, error) {
	if cfg.LLM.LightCheck.Provider != "jev" || !slices.ContainsFunc(cfg.Checks(), func(c model.Check) bool { return len(c.Context) > 0 }) {
		return nil, nil
	}
	if cfg.LLM.DeepCheck.Provider == "" {
		return nil, errors.New("context_files needs llm.deep_check.provider: anthropic when llm.light_check.provider is jev")
	}
	return anthropic.New(anthropic.Options{Model: cfg.LLM.DeepCheck.Model, MaxPlanChars: cfg.LLM.MaxPlanChars, MaxTokens: cfg.LLM.MaxTokens, APIKey: os.Getenv("ANTHROPIC_API_KEY")}), nil
}

// mock is for CLI end-to-end tests. Answers are read from the TFREVIEW_MOCK_ANSWERS JSON.
func mockFromEnv() (llm.Provider, error) {
	p := &mock.Provider{Answers: map[string][]llm.Answer{}}
	raw := os.Getenv("TFREVIEW_MOCK_ANSWERS")
	if raw == "" {
		return p, nil
	}
	var in map[string][]struct {
		CheckID string `json:"check_id"`
		Verdict string `json:"verdict"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return nil, fmt.Errorf("TFREVIEW_MOCK_ANSWERS: %w", err)
	}
	for target, answers := range in {
		for _, a := range answers {
			p.Answers[target] = append(p.Answers[target], llm.Answer{CheckID: a.CheckID, Kind: model.VerdictKind(a.Verdict), Reason: a.Reason})
		}
	}
	return p, nil
}
