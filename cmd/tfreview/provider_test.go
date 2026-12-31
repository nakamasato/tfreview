package main

import (
	"testing"

	"github.com/nakamasato/tfreview/internal/config"
	"github.com/nakamasato/tfreview/internal/model"
	"github.com/stretchr/testify/require"
)

func TestNewReader(t *testing.T) {
	for name, tc := range map[string]struct {
		light, deep string
		context     bool
		reader, err bool
	}{
		"prose judge reads the files itself": {light: "anthropic", context: true},
		"jev without context files":          {light: "jev"},
		"jev hands them to the deep check":   {light: "jev", deep: "anthropic", context: true, reader: true},
		"jev alone cannot judge them":        {light: "jev", context: true, err: true},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := config.Parse([]byte("aspects: [{id: d, title: D, checks: [{id: rules, severity: high, instructions: breaks a rule}]}]"))
			require.NoError(t, err)
			cfg.LLM.LightCheck.Provider, cfg.LLM.DeepCheck.Provider = tc.light, tc.deep
			if tc.context {
				cfg.Aspects[0].Checks[0].Context = []model.ContextFile{{Path: "rules.md", Body: "rule one"}}
			}
			r, err := newReader(cfg)
			require.Equal(t, tc.err, err != nil)
			require.Equal(t, tc.reader, r != nil)
		})
	}
}
