// Package model defines the vocabulary for verdicts (severities, verdicts, checks).
package model

import (
	"fmt"
	"slices"
	"strings"
)

type Severity string

const (
	SeverityNone     Severity = "none"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
)

var severityRank = map[Severity]int{SeverityNone: 0, SeverityMedium: 1, SeverityHigh: 2, SeverityCritical: 3}

func ParseSeverity(s string) (Severity, error) {
	sv := Severity(s)
	if _, ok := severityRank[sv]; !ok {
		return "", fmt.Errorf("unknown severity %q (want none|medium|high|critical)", s)
	}
	return sv, nil
}

func (s Severity) Rank() int { return severityRank[s] }

func MaxSeverity(a, b Severity) Severity {
	if b.Rank() > a.Rank() {
		return b
	}
	return a
}

func SeverityAtLeast(s, threshold Severity) bool { return s.Rank() >= threshold.Rank() }

type VerdictKind string

const (
	VerdictHit          VerdictKind = "hit"
	VerdictMiss         VerdictKind = "miss"
	VerdictUnverifiable VerdictKind = "unverifiable"
	VerdictSkipped      VerdictKind = "skipped"
)

// skipped is at the lowest rank because "could not evaluate" is weaker information
// than "no match" (miss). When merging across targets, skipped should not override miss.
var verdictRank = map[VerdictKind]int{VerdictSkipped: 0, VerdictMiss: 1, VerdictUnverifiable: 2, VerdictHit: 3}

func (v VerdictKind) Rank() int { return verdictRank[v] }

type Source string

const (
	SourceRule Source = "rule"
	SourceLLM  Source = "llm"
)

type Verdict struct {
	CheckID        string          `json:"check_id"`
	Kind           VerdictKind     `json:"verdict"`
	Reason         string          `json:"reason"`
	Source         Source          `json:"source"`
	Severity       Severity        `json:"severity,omitempty"`
	Resources      []string        `json:"resources,omitempty"`
	ResourceScores []ResourceScore `json:"resource_scores,omitempty"`
	// Score is the highest probability a scoring judge gave any change for this check.
	// It is kept after a closer look settles the check, because what the first pass
	// scored is what the thresholds are calibrated against.
	Score float64 `json:"score,omitempty"`
}

// ResourceScore is one scoring judge's probability for one check on one plan resource.
type ResourceScore struct {
	Target   string  `json:"target"`
	Resource string  `json:"resource"`
	Action   string  `json:"action"`
	Score    float64 `json:"score"`
}

type Match struct {
	Actions []string `json:"actions,omitempty" yaml:"actions"`
	Types   []string `json:"types,omitempty" yaml:"types"`
	Targets []string `json:"targets,omitempty" yaml:"targets"`
}

func (m Match) IsZero() bool {
	return len(m.Actions) == 0 && len(m.Types) == 0 && len(m.Targets) == 0
}

type OnMatch string

const (
	OnMatchHit          OnMatch = "hit"
	OnMatchAsk          OnMatch = "ask"
	OnMatchUnverifiable OnMatch = "unverifiable"
)

const (
	RequiresDiff = "diff"
	RequiresPR   = "pr"
)

func HasRequirement(reqs []string, req string) bool { return slices.Contains(reqs, req) }

// Criteria bounds a proposition by saying what puts it on each side. It exists because
// a probability-only judge has nowhere to record an exception it noticed, so every
// exclusion has to be stated up front instead of left to the judge's discretion.
type Criteria struct {
	True  string
	False string
}

type Check struct {
	ID       string
	Severity Severity
	Match    Match
	OnMatch  OnMatch
	// Instructions states the check as a proposition. It is the only phrasing a config
	// carries: a second one written for a prose judge would be a second source of truth
	// that drifts, so the prose form is derived from this one instead.
	Instructions string
	Criteria     *Criteria
	Requires     []string
	// Context holds the documents the proposition refers to, such as written design rules.
	Context []ContextFile
}

type ContextFile struct {
	Path string
	Body string
}

// Prose renders the check for a judge that answers in prose rather than scoring. The
// two sides of Criteria become the inclusions and exclusions such a question would
// otherwise have worded as asides.
func (c Check) Prose() string {
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(c.Instructions))
	if c.Criteria == nil {
		return sb.String()
	}
	if t := strings.TrimSpace(c.Criteria.True); t != "" {
		sb.WriteString(" This holds when " + t + ".")
	}
	if f := strings.TrimSpace(c.Criteria.False); f != "" {
		sb.WriteString(" It does not hold for " + f + ".")
	}
	return sb.String()
}

type Aspect struct {
	ID     string
	Title  string
	Checks []Check
}

// Checkpoint is knowledge attached to a resource type. It is always LLM-judged:
// Severity is what the config author declared for the class of problem, while the
// Severity on a resulting Verdict is what the model judged for this plan.
type Checkpoint struct {
	ID         string
	Aspect     string
	Severity   Severity
	Guidance   string
	Requires   []string
	References []string
}
