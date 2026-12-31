// Package config reads .tfreview.yaml and converts it into judgment criteria.
package config

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/nakamasato/tfreview/internal/model"
)

//go:embed default.yaml
var defaultYAML []byte

type Error struct{ Msg string }

func (e *Error) Error() string { return "invalid config: " + e.Msg }

func errorf(format string, a ...any) error { return &Error{Msg: fmt.Sprintf(format, a...)} }

type LLM struct {
	LightCheck CheckProvider `yaml:"light_check"`
	DeepCheck  CheckProvider `yaml:"deep_check"`
	// Deprecated flat fields are retained as aliases for existing Go callers and configs.
	Provider      string             `yaml:"provider,omitempty"`
	Model         string             `yaml:"model,omitempty"`
	DeepDiveModel string             `yaml:"deep_dive_model,omitempty"`
	MaxPlanChars  int                `yaml:"max_plan_chars"`
	MaxDiffChars  int                `yaml:"max_diff_chars"`
	MaxPRChars    int                `yaml:"max_pr_chars"`
	MaxInputChars int                `yaml:"max_input_chars"`
	MaxTokens     int                `yaml:"max_tokens"`
	Pricing       map[string]float64 `yaml:"pricing"`
	Jev           Jev                `yaml:"jev"`
	// DeepDive names the provider that takes a second look at what the first pass left
	// undecided. Empty leaves those checks unverifiable.
	DeepDive string `yaml:"deep_dive"`
}

type CheckProvider struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
}

// Jev configures the scoring judge. Its thresholds turn a probability into a verdict:
// at or above HitThreshold is a hit, at or below MissThreshold a miss, and the band
// between them is undecided, which is what escalates a check to the next stage.
type Jev struct {
	Model         string  `yaml:"model"`
	HitThreshold  float64 `yaml:"hit_threshold"`
	MissThreshold float64 `yaml:"miss_threshold"`
	// MaxValueChars shortens long individual attribute values. Keys are never dropped.
	MaxValueChars int `yaml:"max_value_chars"`
	Concurrency   int `yaml:"concurrency"`
}

// Comment customizes the PR comment and the approving review. The *File fields
// name Go text/template files relative to the config file's directory; Load
// reads them into Template and ApproveTemplate. Empty means the built-in text.
type Comment struct {
	TemplateFile        string `yaml:"template_file"`
	ApproveTemplateFile string `yaml:"approve_template_file"`

	Template        string `yaml:"-"`
	ApproveTemplate string `yaml:"-"`
}

type Config struct {
	Language    string
	Comment     Comment
	LLM         LLM
	Aspects     []model.Aspect
	Checkpoints map[string][]model.Checkpoint
	Digest      string
}

type rawCheck struct {
	ID             string         `yaml:"id"`
	Severity       string         `yaml:"severity"`
	Level          string         `yaml:"level"` // legacy; only to produce a migration error
	Match          map[string]any `yaml:"match"`
	VerdictOnMatch string         `yaml:"verdict_on_match"`
	Instructions   string         `yaml:"instructions"`
	// A map rather than a struct because YAML reads a bare `true:` as a boolean key,
	// which no struct field can be named after. Decoding into a string-keyed map
	// accepts both `true:` and `"true":`.
	Criteria     map[string]string `yaml:"criteria"`
	Requires     []string          `yaml:"requires"`
	ContextFiles []string          `yaml:"context_files"`
}

type rawAspect struct {
	ID     string     `yaml:"id"`
	Title  string     `yaml:"title"`
	Checks []rawCheck `yaml:"checks"`
}

type rawCheckpoint struct {
	ID         string   `yaml:"id"`
	Aspect     string   `yaml:"aspect"`
	Severity   string   `yaml:"severity"`
	Guidance   string   `yaml:"guidance"`
	Requires   []string `yaml:"requires"`
	References []string `yaml:"references"`
}

type rawConfig struct {
	Language    string                     `yaml:"language"`
	Comment     Comment                    `yaml:"comment"`
	LLM         LLM                        `yaml:"llm"`
	Aspects     *[]rawAspect               `yaml:"aspects"`
	Categories  *[]rawAspect               `yaml:"categories"` // legacy
	Checkpoints map[string][]rawCheckpoint `yaml:"checkpoints_for_resource"`
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(b)
	if err != nil {
		return nil, err
	}
	if err := c.loadTemplates(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if err := c.loadContextFiles(filepath.Dir(path)); err != nil {
		return nil, err
	}
	return c, nil
}

const (
	maxTemplateBytes = 64 << 10
	maxContextBytes  = 64 << 10
)

// readRegular reads name inside root. Lstat does not follow the last component, so a
// symlink that points at another workspace file is refused rather than followed.
func readRegular(root *os.Root, key, name string, limit int64) (string, error) {
	if fi, err := root.Lstat(name); err != nil {
		return "", errorf("%s: %v", key, err)
	} else if !fi.Mode().IsRegular() {
		return "", errorf("%s: %q must be a regular file, not a symlink or directory", key, name)
	}
	f, err := root.Open(name)
	if err != nil {
		return "", errorf("%s: %v", key, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", errorf("%s: %v", key, err)
	}
	if int64(len(b)) > limit {
		return "", errorf("%s: %s is larger than %d bytes", key, name, limit)
	}
	return string(b), nil
}

// loadContextFiles fills in the documents the checks are judged against and mixes them
// into the digest: a rule edited in one of them has to invalidate verdicts reused from
// state, exactly as an edit to the config does.
func (c *Config) loadContextFiles(dir string) error {
	var root *os.Root
	bodies := map[string]string{}
	for i := range c.Aspects {
		for j := range c.Aspects[i].Checks {
			ck := &c.Aspects[i].Checks[j]
			for k := range ck.Context {
				name := ck.Context[k].Path
				if _, ok := bodies[name]; !ok {
					if root == nil {
						r, err := os.OpenRoot(dir)
						if err != nil {
							return errorf("context_files: %v", err)
						}
						defer func() { _ = r.Close() }()
						root = r
					}
					body, err := readRegular(root, fmt.Sprintf("check %q: context_files", ck.ID), name, maxContextBytes)
					if err != nil {
						return err
					}
					bodies[name] = body
				}
				ck.Context[k].Body = bodies[name]
			}
		}
	}
	if len(bodies) == 0 {
		return nil
	}
	h := sha256.New()
	_, _ = io.WriteString(h, c.Digest)
	for _, name := range slices.Sorted(maps.Keys(bodies)) {
		_, _ = fmt.Fprintf(h, "\x00%s\x00%d\x00%s", name, len(bodies[name]), bodies[name])
	}
	c.Digest = "sha256:" + hex.EncodeToString(h.Sum(nil))
	return nil
}

// loadTemplates reads the template files through an os.Root, so neither "..", an
// absolute path nor a symlink can reach a file outside the config's directory.
// The config comes from the PR branch, and whatever the template file holds ends
// up in a PR comment, so a path to a runner file must not be readable this way.
// Errors are *Error (not wrapped) so a missing template is not mistaken for a
// missing config, which loadConfig would answer with the built-in defaults.
func (c *Config) loadTemplates(dir string) error {
	if c.Comment.TemplateFile == "" && c.Comment.ApproveTemplateFile == "" {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errorf("comment: %v", err)
	}
	defer func() { _ = root.Close() }()
	read := func(key, name string, dst *string) error {
		if name == "" {
			return nil
		}
		b, err := readRegular(root, key, name, maxTemplateBytes)
		if err != nil {
			return err
		}
		*dst = b
		return nil
	}
	if err := read("comment.template_file", c.Comment.TemplateFile, &c.Comment.Template); err != nil {
		return err
	}
	return read("comment.approve_template_file", c.Comment.ApproveTemplateFile, &c.Comment.ApproveTemplate)
}

func Parse(raw []byte) (*Config, error) {
	var rc rawConfig
	if err := yaml.Unmarshal(raw, &rc); err != nil {
		return nil, errorf("%v", err)
	}
	if rc.Categories != nil {
		return nil, errorf("categories: has been renamed to aspects:")
	}

	digestInput := raw
	if rc.Aspects == nil && rc.Checkpoints == nil {
		var def rawConfig
		if err := yaml.Unmarshal(defaultYAML, &def); err != nil {
			return nil, fmt.Errorf("builtin default.yaml is broken: %w", err)
		}
		rc.Aspects = def.Aspects
		rc.Checkpoints = def.Checkpoints
		// Mix the builtin defaults into the digest so state is invalidated when they change too.
		digestInput = append(append([]byte{}, raw...), defaultYAML...)
	}

	for _, f := range [][2]string{{"comment.template_file", rc.Comment.TemplateFile}, {"comment.approve_template_file", rc.Comment.ApproveTemplateFile}} {
		if f[1] == "" {
			continue
		}
		if !filepath.IsLocal(f[1]) {
			return nil, errorf("%s: %q must be a relative path inside the config file's directory", f[0], f[1])
		}
		// The config directory is usually the whole workspace, which also holds
		// files the job generated (a plan JSON, credentials). Any such file that
		// parses as a template would be posted to the PR, so only .tmpl is read.
		if filepath.Ext(f[1]) != ".tmpl" {
			return nil, errorf("%s: %q must have the .tmpl extension", f[0], f[1])
		}
	}

	c := &Config{Language: rc.Language, Comment: rc.Comment, LLM: rc.LLM}
	if c.Language == "" {
		c.Language = "en"
	}
	if err := defaultJev(&c.LLM.Jev); err != nil {
		return nil, err
	}
	if c.LLM.LightCheck.Provider == "" {
		c.LLM.LightCheck.Provider = c.LLM.Provider
	}
	if c.LLM.LightCheck.Provider == "" {
		c.LLM.LightCheck.Provider = "anthropic"
	}
	if c.LLM.LightCheck.Provider == "jev" {
		if c.LLM.LightCheck.Model == "" {
			c.LLM.LightCheck.Model = c.LLM.Jev.Model
		}
		c.LLM.Jev.Model = c.LLM.LightCheck.Model
	}
	if c.LLM.LightCheck.Model == "" {
		c.LLM.LightCheck.Model = c.LLM.Model
		if c.LLM.LightCheck.Model == "" {
			c.LLM.LightCheck.Model = "claude-sonnet-5-5"
		}
	}
	if c.LLM.DeepCheck.Provider == "" {
		c.LLM.DeepCheck.Provider = c.LLM.DeepDive
	}
	if c.LLM.DeepCheck.Model == "" {
		c.LLM.DeepCheck.Model = c.LLM.DeepDiveModel
	}
	if c.LLM.DeepCheck.Provider == "" && c.LLM.DeepDiveModel == "" {
		// The model has no effect while the second phase is disabled.
		c.LLM.DeepCheck.Model = "claude-sonnet-5-5"
	} else if c.LLM.DeepCheck.Model == "" {
		c.LLM.DeepCheck.Model = "claude-sonnet-5-5"
	}
	switch c.LLM.LightCheck.Provider {
	case "anthropic", "claude-cli", "jev", "mock":
	default:
		return nil, errorf("llm.light_check.provider %q is not supported (anthropic|claude-cli|jev|mock)", c.LLM.LightCheck.Provider)
	}
	switch c.LLM.DeepCheck.Provider {
	case "", "anthropic":
	default:
		return nil, errorf("llm.deep_check.provider %q is not supported (anthropic)", c.LLM.DeepCheck.Provider)
	}
	// Keep old exported fields in sync for existing integrations.
	c.LLM.Provider, c.LLM.Model = c.LLM.LightCheck.Provider, c.LLM.LightCheck.Model
	c.LLM.DeepDive, c.LLM.DeepDiveModel = c.LLM.DeepCheck.Provider, c.LLM.DeepCheck.Model
	if c.LLM.MaxPlanChars == 0 {
		c.LLM.MaxPlanChars = 100000
	}
	if c.LLM.MaxDiffChars == 0 {
		c.LLM.MaxDiffChars = 60000
	}
	if c.LLM.MaxPRChars == 0 {
		c.LLM.MaxPRChars = 8000
	}
	if c.LLM.MaxInputChars == 0 {
		c.LLM.MaxInputChars = 160000
	}
	if c.LLM.MaxTokens == 0 {
		c.LLM.MaxTokens = 128000
	}
	if rc.Aspects == nil || len(*rc.Aspects) == 0 {
		return nil, errorf("aspects must not be empty")
	}
	seenAspect := map[string]bool{}
	seenCheck := map[string]bool{}
	for _, rasp := range *rc.Aspects {
		if rasp.ID == "" || seenAspect[rasp.ID] {
			return nil, errorf("aspect id %q is empty or duplicated", rasp.ID)
		}
		seenAspect[rasp.ID] = true
		asp := model.Aspect{ID: rasp.ID, Title: rasp.Title}
		if asp.Title == "" {
			asp.Title = asp.ID
		}
		for _, rck := range rasp.Checks {
			ck, err := convertCheck(rck)
			if err != nil {
				return nil, err
			}
			if seenCheck[ck.ID] {
				return nil, errorf("check id %q is duplicated", ck.ID)
			}
			seenCheck[ck.ID] = true
			asp.Checks = append(asp.Checks, ck)
		}
		c.Aspects = append(c.Aspects, asp)
	}

	if len(rc.Checkpoints) > 0 {
		c.Checkpoints = map[string][]model.Checkpoint{}
		for _, resourceType := range slices.Sorted(maps.Keys(rc.Checkpoints)) {
			if resourceType == "" {
				return nil, errorf("checkpoints_for_resource: resource type must not be empty")
			}
			for _, rcp := range rc.Checkpoints[resourceType] {
				cp, err := convertCheckpoint(resourceType, rcp)
				if err != nil {
					return nil, err
				}
				if !seenAspect[cp.Aspect] {
					return nil, errorf("checkpoint %q: unknown aspect %q", cp.ID, cp.Aspect)
				}
				if seenCheck[cp.ID] {
					return nil, errorf("checkpoint id %q is duplicated", cp.ID)
				}
				seenCheck[cp.ID] = true
				c.Checkpoints[resourceType] = append(c.Checkpoints[resourceType], cp)
			}
		}
	}

	sum := sha256.Sum256(digestInput)
	c.Digest = "sha256:" + hex.EncodeToString(sum[:])
	return c, nil
}

// The thresholds start at the band the API documentation uses in its own examples.
// That band is neither calibrated nor optimal for these checks, so it is a starting
// point for eval to move, not a recommendation.
func defaultJev(j *Jev) error {
	if j.Model == "" {
		j.Model = "jev-latest"
	}
	if j.HitThreshold == 0 {
		j.HitThreshold = 0.70
	}
	if j.MissThreshold == 0 {
		j.MissThreshold = 0.30
	}
	if j.MaxValueChars == 0 {
		j.MaxValueChars = 2000
	}
	if j.Concurrency == 0 {
		j.Concurrency = 4
	}
	if j.MissThreshold <= 0 || j.HitThreshold >= 1 {
		return errorf("llm.jev: thresholds must be within 0 < miss_threshold and hit_threshold < 1")
	}
	if j.MissThreshold > j.HitThreshold {
		return errorf("llm.jev: miss_threshold %v must not be above hit_threshold %v", j.MissThreshold, j.HitThreshold)
	}
	if j.Concurrency < 1 {
		return errorf("llm.jev: concurrency must be at least 1")
	}
	if j.MaxValueChars < 1 {
		return errorf("llm.jev: max_value_chars must be at least 1")
	}
	return nil
}

func convertCheck(r rawCheck) (model.Check, error) {
	if r.ID == "" {
		return model.Check{}, errorf("check id must not be empty")
	}
	if r.Level != "" {
		return model.Check{}, errorf("check %q: level: has been renamed to severity:", r.ID)
	}
	severity, err := model.ParseSeverity(r.Severity)
	if err != nil {
		return model.Check{}, errorf("check %q: %v", r.ID, err)
	}
	if err := validateRequires(r.ID, r.Requires); err != nil {
		return model.Check{}, err
	}
	m, err := convertMatch(r.ID, r.Match)
	if err != nil {
		return model.Check{}, err
	}
	on := model.OnMatch(r.VerdictOnMatch)
	if on == "" {
		on = model.OnMatchHit
	}
	switch on {
	case model.OnMatchHit, model.OnMatchAsk, model.OnMatchUnverifiable:
	default:
		return model.Check{}, errorf("check %q: unknown verdict_on_match %q (hit|ask|unverifiable)", r.ID, r.VerdictOnMatch)
	}
	judged := r.Instructions != ""
	if len(r.ContextFiles) > 0 && !judged {
		return model.Check{}, errorf("check %q: context_files needs instructions", r.ID)
	}
	for _, f := range r.ContextFiles {
		// The workspace also holds files the job generated (a plan JSON, credentials),
		// and whatever is read here is sent to the LLM, so only documents are accepted.
		if !filepath.IsLocal(f) || filepath.Ext(f) != ".md" {
			return model.Check{}, errorf("check %q: context_files: %q must be a relative path to a .md file inside the config file's directory", r.ID, f)
		}
	}
	if len(r.Criteria) > 0 && !judged {
		return model.Check{}, errorf("check %q: criteria bounds instructions, so it needs instructions", r.ID)
	}
	for k := range r.Criteria {
		if k != "true" && k != "false" {
			return model.Check{}, errorf("check %q: unknown criteria key %q (true|false)", r.ID, k)
		}
	}
	if m.IsZero() && !judged {
		return model.Check{}, errorf("check %q: needs at least one of match or instructions", r.ID)
	}
	if m.IsZero() && on != model.OnMatchHit {
		return model.Check{}, errorf("check %q: verdict_on_match %q requires match", r.ID, on)
	}
	if on == model.OnMatchAsk && !judged {
		return model.Check{}, errorf("check %q: verdict_on_match ask requires instructions", r.ID)
	}
	if !m.IsZero() && (on == model.OnMatchHit || on == model.OnMatchUnverifiable) && judged {
		return model.Check{}, errorf("check %q: instructions have no effect with verdict_on_match %q; use ask or remove them", r.ID, on)
	}
	ck := model.Check{
		ID: r.ID, Severity: severity, Match: m, OnMatch: on,
		Instructions: r.Instructions, Requires: r.Requires,
	}
	for _, f := range r.ContextFiles {
		ck.Context = append(ck.Context, model.ContextFile{Path: f})
	}
	if len(r.Criteria) > 0 {
		ck.Criteria = &model.Criteria{True: r.Criteria["true"], False: r.Criteria["false"]}
	}
	return ck, nil
}

func convertCheckpoint(resourceType string, r rawCheckpoint) (model.Checkpoint, error) {
	if r.ID == "" {
		return model.Checkpoint{}, errorf("checkpoints_for_resource %q: checkpoint id must not be empty", resourceType)
	}
	if r.Aspect == "" {
		return model.Checkpoint{}, errorf("checkpoint %q: aspect is required", r.ID)
	}
	sev, err := model.ParseSeverity(r.Severity)
	if err != nil || sev == model.SeverityNone {
		return model.Checkpoint{}, errorf("checkpoint %q: severity must be medium, high or critical", r.ID)
	}
	if strings.TrimSpace(r.Guidance) == "" {
		return model.Checkpoint{}, errorf("checkpoint %q: guidance must not be empty", r.ID)
	}
	if err := validateRequires(r.ID, r.Requires); err != nil {
		return model.Checkpoint{}, err
	}
	for _, ref := range r.References {
		if !strings.HasPrefix(ref, "http://") && !strings.HasPrefix(ref, "https://") {
			return model.Checkpoint{}, errorf("checkpoint %q: reference %q must be an http(s) URL", r.ID, ref)
		}
	}
	return model.Checkpoint{
		ID: r.ID, Aspect: r.Aspect, Severity: sev, Guidance: r.Guidance,
		Requires: r.Requires, References: r.References,
	}, nil
}

func validateRequires(id string, reqs []string) error {
	for _, req := range reqs {
		if req != model.RequiresDiff && req != model.RequiresPR {
			return errorf("check %q: unknown requires %q (diff|pr)", id, req)
		}
	}
	return nil
}

func convertMatch(id string, raw map[string]any) (model.Match, error) {
	var m model.Match
	for k, v := range raw {
		list, err := stringList(v)
		if err != nil {
			return m, errorf("check %q: match.%s must be a list of strings", id, k)
		}
		switch k {
		case "actions":
			m.Actions = list
		case "types":
			m.Types = list
		case "targets":
			m.Targets = list
		default:
			return m, errorf("check %q: unknown match key %q (actions|types|targets)", id, k)
		}
	}
	return m, nil
}

func stringList(v any) ([]string, error) {
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("not a list")
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, ok := it.(string)
		if !ok {
			return nil, fmt.Errorf("not a string")
		}
		out = append(out, s)
	}
	return out, nil
}

func (c *Config) Checks() []model.Check {
	var out []model.Check
	for _, asp := range c.Aspects {
		out = append(out, asp.Checks...)
	}
	return out
}

func (c *Config) Check(id string) (model.Check, bool) {
	for _, ck := range c.Checks() {
		if ck.ID == id {
			return ck, true
		}
	}
	return model.Check{}, false
}

func (c *Config) AspectOf(checkID string) (model.Aspect, bool) {
	for _, asp := range c.Aspects {
		for _, ck := range asp.Checks {
			if ck.ID == checkID {
				return asp, true
			}
		}
	}
	return model.Aspect{}, false
}

func (c *Config) CheckpointsFor(resourceType string) []model.Checkpoint {
	return c.Checkpoints[resourceType]
}

func (c *Config) Checkpoint(id string) (model.Checkpoint, bool) {
	for _, cps := range c.Checkpoints {
		for _, cp := range cps {
			if cp.ID == id {
				return cp, true
			}
		}
	}
	return model.Checkpoint{}, false
}
