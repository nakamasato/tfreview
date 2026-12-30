package render

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/nakamasato/tfreview/internal/llm"
	"github.com/nakamasato/tfreview/internal/model"
	"github.com/nakamasato/tfreview/internal/plan"
)

const (
	Begin = "<!-- tfreview:begin -->"
	End   = "<!-- tfreview:end -->"
)

var severityEmoji = map[model.Severity]string{model.SeverityNone: "🟢", model.SeverityMedium: "🟡", model.SeverityHigh: "🔴", model.SeverityCritical: "🔴"}

// ApproveBody is the text of the approving review. It states what was actually
// evaluated, so a reader of the PR timeline can tell a real pass from an empty one.
func ApproveBody(r *Result) string {
	if r.NoChanges {
		return "🟢 tfreview: no risk found\n\nNo changes in any target, so nothing needed review."
	}
	checks := 0
	for _, c := range r.Categories {
		checks += len(c.Checks)
	}
	var sum plan.Counts
	for _, tr := range r.Targets {
		sum.Add += tr.Counts.Add
		sum.Change += tr.Counts.Change
		sum.Destroy += tr.Counts.Destroy
		sum.Replace += tr.Counts.Replace
		sum.Import += tr.Counts.Import
	}
	var changes []string
	for _, p := range []struct {
		n     int
		label string
	}{{sum.Add, "add"}, {sum.Change, "change"}, {sum.Destroy, "destroy"}, {sum.Replace, "replace"}, {sum.Import, "import"}} {
		if p.n > 0 {
			changes = append(changes, fmt.Sprintf("%d to %s", p.n, p.label))
		}
	}
	return fmt.Sprintf("🟢 tfreview: no risk found\n\n%s across %s (%s) matched no risk criteria. Details are in the tfreview comment.",
		plural(checks, "check"), plural(len(r.Targets), "target"), strings.Join(changes, ", "))
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func Comment(r *Result) string {
	s := t(r.Language)
	var b strings.Builder

	// The heading conveys risk level through text alone. The badges (shields.io)
	// are an external service, so the heading duplicates that info to survive an outage.
	switch {
	case r.Incomplete:
		suffix := ""
		if len(r.Unevaluated) > 0 {
			suffix = " (" + strings.Join(r.Unevaluated, ", ") + ")"
		}
		fmt.Fprintf(&b, "## 🔵 Risk: %s%s\n\n", s.Incomplete, suffix)
	case r.Score == model.SeverityNone:
		b.WriteString("## 🟢 Risk: none\n\n")
	default:
		fmt.Fprintf(&b, "## %s Risk: %s\n\n", severityEmoji[r.Score], r.Score)
	}

	if r.NoPlans {
		b.WriteString(s.NoPlans + "\n\n")
		writeMeta(&b, r)
		return wrap(b.String())
	}

	writeBadges(&b, r)

	if r.NoChanges {
		b.WriteString(s.NoChanges + "\n\n")
		writeTargets(&b, r, s)
		writeMeta(&b, r)
		return wrap(b.String())
	}

	fmt.Fprintf(&b, "| %s | %s | %s |\n| --- | --- | --- |\n", s.Category, s.Risk, s.Hits)
	for _, c := range r.Categories {
		fmt.Fprintf(&b, "| %s | %s %s | %d/%d |\n", c.Title, severityEmoji[c.Score], c.Score, c.Hits, c.Total)
	}
	b.WriteString("\n")

	if len(r.PrimaryChecks) > 0 || len(r.DeepChecks) > 0 || r.DeepEnabled {
		fmt.Fprintf(&b, "<details><summary>Light Review (%s)</summary>\n\n", r.Provider)
		if r.Provider == "jev" {
			fmt.Fprintf(&b, "score ≤ %.2f = likely safe · score ≥ %.2f = likely risk · middle scores need review.\n\n", r.JevMissThreshold, r.JevHitThreshold)
			writeJevMatrix(&b, r.PrimaryChecks, r.JevMissThreshold, r.JevHitThreshold)
		}
		writePhaseChecks(&b, r.PrimaryChecks)
		b.WriteString("</details>\n\n")
		if r.DeepEnabled || r.DeepUsage.Calls > 0 {
			b.WriteString("<details><summary>Deep Review (Claude)</summary>\n\n")
			if len(r.DeepChecks) == 0 {
				b.WriteString(phase2NotRunReason(r) + "\n\n")
			} else {
				writePhaseChecks(&b, r.DeepChecks)
			}
			b.WriteString("</details>\n\n")
		}
	}

	fmt.Fprintf(&b, "<details><summary>%s</summary>\n\n| %s | %s | %s | %s |\n| --- | --- | --- | --- |\n", s.Checks, s.Check, s.Level, s.Verdict, s.Reason)
	for _, c := range r.Categories {
		for _, ck := range c.Checks {
			icon := "🤖"
			if ck.Source == model.SourceRule {
				icon = "🔧"
			}
			fmt.Fprintf(&b, "| %s | %s | %s %s | %s |\n", ck.ID, ck.Level, icon, ck.Verdict, cell(ck.Reason))
		}
	}
	b.WriteString("\n</details>\n\n")

	writeTargets(&b, r, s)

	if r.ConfigPath != "" {
		if r.Repo != "" {
			fmt.Fprintf(&b, "%s: [`%s`](https://github.com/%s/blob/%s/%s)\n\n", s.Criteria, r.ConfigPath, r.Repo, r.HeadSHA, r.ConfigPath)
		} else {
			fmt.Fprintf(&b, "%s: `%s`\n\n", s.Criteria, r.ConfigPath)
		}
	}
	if r.Usage.Calls > 0 {
		fmt.Fprintf(&b, "<sub>**total cost**: $%.4f</sub>\n<sub>%s</sub>\n", r.CostUSD, usageLine(r.Model, r.Usage, s, r.CostUSD-r.DeepCostUSD))
		if r.DeepUsage.Calls > 0 {
			fmt.Fprintf(&b, "<sub>%s</sub>\n", usageLine(r.DeepModel, r.DeepUsage, s, r.DeepCostUSD))
		} else if r.DeepEnabled {
			fmt.Fprintf(&b, "<sub>**%s**: not called · 0 tokens · ≈ $0.0000</sub>\n", r.DeepModel)
		}
	}
	writeMeta(&b, r)
	return wrap(b.String())
}

func writePhaseChecks(b *strings.Builder, checks []PhaseCheck) {
	if len(checks) == 0 {
		b.WriteString("No checks evaluated in this phase.\n\n")
		return
	}
	b.WriteString("| Check | Result | Score | Resources | Reason |\n| --- | --- | ---: | --- | --- |\n")
	for _, ck := range checks {
		score := "—"
		if ck.Score > 0 {
			score = fmt.Sprintf("%.2f", ck.Score)
		}
		resources := strings.Join(ck.Resources, ", ")
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s |\n", cell(ck.ID), ck.Verdict, score, cell(resources), cell(ck.Reason))
	}
	b.WriteString("\n")
}

func writeJevMatrix(b *strings.Builder, checks []PhaseCheck, missThreshold, hitThreshold float64) {
	type row struct {
		target, resource, action string
		values                   []string
	}
	var perspectives []string
	rows := make([]row, 0)
	indices := make(map[string]int)
	for _, check := range checks {
		perspectives = append(perspectives, check.ID)
		for _, score := range check.ResourceScores {
			key := score.Target + "\x00" + score.Resource
			index, ok := indices[key]
			if !ok {
				index = len(rows)
				indices[key] = index
				rows = append(rows, row{target: score.Target, resource: score.Resource, action: score.Action, values: make([]string, len(checks))})
			}
			icon := "🟡"
			if score.Score <= missThreshold {
				icon = "🟢"
			} else if score.Score >= hitThreshold {
				icon = "🔴"
			}
			rows[index].values[len(perspectives)-1] = fmt.Sprintf("%s %.2f", icon, score.Score)
		}
	}
	if len(rows) == 0 {
		return
	}
	b.WriteString("**Jev resource × perspective scores**\n\n")
	b.WriteString("| Terraform resource | Action |")
	for _, perspective := range perspectives {
		fmt.Fprintf(b, " %s |", cell(perspective))
	}
	b.WriteString("\n| --- | --- |")
	for range perspectives {
		b.WriteString(" ---: |")
	}
	b.WriteString("\n")
	for _, item := range rows {
		fmt.Fprintf(b, "| %s<br><sub>%s</sub> | %s |", cell(item.resource), cell(item.target), cell(item.action))
		for _, value := range item.values {
			fmt.Fprintf(b, " %s |", value)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
}

func phase2NotRunReason(r *Result) string {
	if !r.DeepEnabled {
		return "Not run · no second-pass LLM is configured; set `llm.deep_check.provider: anthropic` to enable individual judgments."
	}
	for _, check := range r.PrimaryChecks {
		if (check.Verdict == model.VerdictUnverifiable || check.Verdict == model.VerdictHit && len(check.ResourceScores) > 0) && len(check.Resources) > 0 {
			return "Not run · a second-pass provider is configured, but no individual judgments were recorded."
		}
	}
	if r.Provider == "jev" {
		return "Not run · no Jev score reached the hit threshold or fell between the thresholds for a resource requiring investigation."
	}
	return "Not run · the primary judge produced no checks requiring a second opinion."
}

func usageLine(model string, u llm.Usage, s texts, cost float64) string {
	return fmt.Sprintf("**%s**: %d %s · in %s / cache write %s / cache read %s / out %s %s · ≈ $%.4f",
		model, u.Calls, s.Calls, commas(u.InputTokens), commas(u.CacheWriteTokens), commas(u.CacheReadTokens), commas(u.OutputTokens), s.Tokens, cost)
}

// wrap closes the comment body between the Begin/End markers. Free text that
// ends up in the body — an LLM-generated Reason, or a category title/check
// ID/target name pulled from a PR-controlled .tfreview.yaml or workspace
// name — might happen to contain a marker-like string such as
// "<!-- tfreview:end -->". Escaping the whole body once here, rather than at
// each call site that writes a field into it, means no future field can
// reopen the marker-corruption bug by skipping escaping.
func wrap(body string) string {
	return Begin + "\n" + escapeHTMLComments(body) + End + "\n"
}

func writeBadges(b *strings.Builder, r *Result) {
	if r.Incomplete {
		// The badge mirrors the heading. When incomplete, the heading only ever shows
		// "incomplete", so skip risk-<score> and use a single risk-incomplete badge.
		fmt.Fprintf(b, "![incomplete](https://img.shields.io/badge/risk-incomplete-%s)", LabelColor("tfreview:unknown"))
	} else {
		fmt.Fprintf(b, "![%s](https://img.shields.io/badge/risk-%s-%s)", r.Score, badgeText(string(r.Score)), LabelColor("tfreview:"+string(r.Score)))
	}
	for _, c := range r.Categories {
		fmt.Fprintf(b, " ![%s](https://img.shields.io/badge/%s-%d%%2F%d-%s)", c.Title, badgeText(c.Title), c.Hits, c.Total, LabelColor("tfreview:"+string(c.Score)))
	}
	b.WriteString("\n\n")
}

// shields.io uses `-` and `_` as separators, so double them up. Everything else gets URL-escaped.
func badgeText(s string) string {
	s = strings.ReplaceAll(s, "-", "--")
	s = strings.ReplaceAll(s, "_", "__")
	return url.PathEscape(s)
}

func writeMeta(b *strings.Builder, r *Result) {
	short := r.HeadSHA
	if len(short) > 7 {
		short = short[:7]
	}
	commit := "`" + short + "`"
	if r.Repo != "" {
		commit = fmt.Sprintf("[`%s`](https://github.com/%s/commit/%s)", short, r.Repo, r.HeadSHA)
	}
	fmt.Fprintf(b, "<sub>**review time**: <relative-time datetime=\"%s\">%s</relative-time></sub>\n<sub>**commit**: %s</sub>\n\n", r.JudgedAt, r.JudgedAt, commit)
}

func writeTargets(b *strings.Builder, r *Result, s texts) {
	fmt.Fprintf(b, "<details><summary>%s</summary>\n\n| %s | + | ~ | - | ± | import | %s |\n| --- | --- | --- | --- | --- | --- | --- |\n", s.Targets, s.Target, s.Judgement)
	for _, t := range r.Targets {
		j := s.Rejudged
		if t.Reused {
			j = s.Reused
		}
		fmt.Fprintf(b, "| %s | %d | %d | %d | %d | %d | %s |\n", t.Target, t.Counts.Add, t.Counts.Change, t.Counts.Destroy, t.Counts.Replace, t.Counts.Import, j)
	}
	b.WriteString("\n</details>\n\n")
}

func cell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return s
}

// Neutralizes HTML comment syntax so a marker-like string ("<!-- tfreview:end -->")
// buried in the body — e.g. via an LLM-generated Reason, or a category title/check
// ID/target name — can't be mistaken by StripBlock/UpsertComment for the real
// Begin/End marker and shift the block boundary. Called once over the whole body
// (see wrap), not per field, so a new field can't reopen this by skipping it.
func escapeHTMLComments(s string) string {
	s = strings.ReplaceAll(s, "<!--", "&lt;!--")
	s = strings.ReplaceAll(s, "-->", "--&gt;")
	return s
}

func commas(n int64) string {
	s := fmt.Sprintf("%d", n)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	return string(out)
}

func StripBlock(body string) string {
	start := strings.Index(body, Begin)
	end := strings.Index(body, End)
	if start < 0 || end < 0 || end < start {
		return body
	}
	return body[:start] + body[end+len(End):]
}
