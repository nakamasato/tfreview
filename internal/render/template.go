package render

import (
	_ "embed"
	"fmt"
	"strings"
	"text/template"

	"github.com/nakamasato/tfreview/internal/model"
	"github.com/nakamasato/tfreview/internal/plan"
)

//go:embed comment.tmpl
var defaultCommentTmpl string

//go:embed approve.tmpl
var defaultApproveTmpl string

// View is the data a comment or approval template runs against: every field of
// Result, the localized fixed texts as T, and the built-in blocks as methods.
// Each block method returns Markdown that already ends with the blank line the
// next block expects, and "" when the block does not apply.
type View struct {
	*Result
	T texts
}

func (v View) Heading() string {
	r, s := v.Result, v.T
	switch {
	case r.Incomplete:
		suffix := ""
		if len(r.Unevaluated) > 0 {
			suffix = " (" + strings.Join(r.Unevaluated, ", ") + ")"
		}
		return fmt.Sprintf("## 🔵 Risk: %s%s\n\n", s.Incomplete, suffix)
	case r.Score == model.SeverityNone:
		return "## 🟢 Risk: none\n\n"
	}
	return fmt.Sprintf("## %s Risk: %s\n\n", severityEmoji[r.Score], r.Score)
}

func (v View) Badges() string {
	var b strings.Builder
	writeBadges(&b, v.Result)
	return b.String()
}

func (v View) CategoryTable() string {
	var b strings.Builder
	fmt.Fprintf(&b, "| %s | %s | %s |\n| --- | --- | --- |\n", v.T.Category, v.T.Risk, v.T.Hits)
	for _, c := range v.Categories {
		fmt.Fprintf(&b, "| %s | %s %s | %d/%d |\n", c.Title, severityEmoji[c.Score], c.Score, c.Hits, c.Total)
	}
	b.WriteString("\n")
	return b.String()
}

func (r *Result) hasReviewPhases() bool {
	return len(r.PrimaryChecks) > 0 || len(r.DeepChecks) > 0 || r.DeepEnabled
}

func (v View) LightReview() string {
	r := v.Result
	if !r.hasReviewPhases() {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<details><summary>Light Review (%s)</summary>\n\n", r.Provider)
	if r.Provider == "jev" {
		fmt.Fprintf(&b, "score ≤ %.2f = likely safe · score ≥ %.2f = likely risk · middle scores need review.\n\n", r.JevMissThreshold, r.JevHitThreshold)
		writeJevMatrix(&b, r.PrimaryChecks, r.JevMissThreshold, r.JevHitThreshold)
	}
	writePhaseChecks(&b, r.PrimaryChecks)
	b.WriteString("</details>\n\n")
	return b.String()
}

func (v View) DeepReview() string {
	r := v.Result
	if !r.hasReviewPhases() || (!r.DeepEnabled && r.DeepUsage.Calls == 0) {
		return ""
	}
	var b strings.Builder
	b.WriteString("<details><summary>Deep Review (Claude)</summary>\n\n")
	if len(r.DeepChecks) == 0 {
		b.WriteString(phase2NotRunReason(r) + "\n\n")
	} else {
		writePhaseChecks(&b, r.DeepChecks)
	}
	b.WriteString("</details>\n\n")
	return b.String()
}

func (v View) CheckTable() string {
	s := v.T
	var b strings.Builder
	fmt.Fprintf(&b, "<details><summary>%s</summary>\n\n| %s | %s | %s | %s |\n| --- | --- | --- | --- |\n", s.Checks, s.Check, s.Level, s.Verdict, s.Reason)
	for _, c := range v.Categories {
		for _, ck := range c.Checks {
			icon := "🤖"
			if ck.Source == model.SourceRule {
				icon = "🔧"
			}
			fmt.Fprintf(&b, "| %s | %s | %s %s | %s |\n", ck.ID, ck.Level, icon, ck.Verdict, cell(ck.Reason))
		}
	}
	b.WriteString("\n</details>\n\n")
	return b.String()
}

func (v View) TargetTable() string {
	var b strings.Builder
	writeTargets(&b, v.Result, v.T)
	return b.String()
}

func (v View) ConfigLink() string {
	r, s := v.Result, v.T
	switch {
	case r.ConfigPath == "":
		return ""
	case r.Repo != "":
		return fmt.Sprintf("%s: [`%s`](https://github.com/%s/blob/%s/%s)\n\n", s.Criteria, r.ConfigPath, r.Repo, r.HeadSHA, r.ConfigPath)
	}
	return fmt.Sprintf("%s: `%s`\n\n", s.Criteria, r.ConfigPath)
}

func (v View) Cost() string {
	r := v.Result
	if r.Usage.Calls == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<sub>**total cost**: $%.4f</sub>\n<sub>%s</sub>\n", r.CostUSD, usageLine(r.Model, r.Usage, v.T, r.CostUSD-r.DeepCostUSD))
	if r.DeepUsage.Calls > 0 {
		fmt.Fprintf(&b, "<sub>%s</sub>\n", usageLine(r.DeepModel, r.DeepUsage, v.T, r.DeepCostUSD))
	} else if r.DeepEnabled {
		fmt.Fprintf(&b, "<sub>**%s**: not called · 0 tokens · ≈ $0.0000</sub>\n", r.DeepModel)
	}
	return b.String()
}

func (v View) Meta() string {
	var b strings.Builder
	writeMeta(&b, v.Result)
	return b.String()
}

// CheckCount is the number of checks that were evaluated.
func (v View) CheckCount() int {
	n := 0
	for _, c := range v.Categories {
		n += len(c.Checks)
	}
	return n
}

// Changes summarizes the planned changes of every target, e.g. "3 to add, 1 to change".
func (v View) Changes() string {
	var sum plan.Counts
	for _, tr := range v.Targets {
		sum.Add += tr.Counts.Add
		sum.Change += tr.Counts.Change
		sum.Destroy += tr.Counts.Destroy
		sum.Replace += tr.Counts.Replace
		sum.Import += tr.Counts.Import
	}
	var parts []string
	for _, p := range []struct {
		n     int
		label string
	}{{sum.Add, "add"}, {sum.Change, "change"}, {sum.Destroy, "destroy"}, {sum.Replace, "replace"}, {sum.Import, "import"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d to %s", p.n, p.label))
		}
	}
	return strings.Join(parts, ", ")
}

func execute(name, builtin, src string, r *Result) (string, error) {
	if src == "" {
		src = builtin
	}
	tm, err := template.New(name).Funcs(template.FuncMap{"plural": plural}).Parse(src)
	if err != nil {
		return "", fmt.Errorf("%s template: %w", name, err)
	}
	var b strings.Builder
	if err := tm.Execute(&b, View{Result: r, T: t(r.Language)}); err != nil {
		return "", fmt.Errorf("%s template: %w", name, err)
	}
	return b.String(), nil
}

// RenderComment renders the PR comment from src, or from the built-in template
// when src is empty. The output is always closed between the Begin/End markers,
// whatever the template does, so UpsertComment can still find it.
func RenderComment(r *Result, src string) (string, error) {
	body, err := execute("comment", defaultCommentTmpl, src, r)
	if err != nil {
		return "", err
	}
	return wrap(body), nil
}

// RenderApprove renders the body of the approving review.
func RenderApprove(r *Result, src string) (string, error) {
	body, err := execute("approve", defaultApproveTmpl, src, r)
	return strings.TrimSpace(body), err
}

// Comment renders the PR comment with the built-in template.
func Comment(r *Result) string {
	body, err := RenderComment(r, "")
	if err != nil {
		panic("render: built-in comment template is broken: " + err.Error())
	}
	return body
}
