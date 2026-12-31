package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func contextConfig(path string) string {
	return "aspects:\n  - id: design\n    checks:\n      - id: design-rules\n        severity: high\n        instructions: breaks a rule\n        context_files: [" + path + "]\n"
}

func TestLoadContextFiles(t *testing.T) {
	dir := writeFiles(t, map[string]string{".tfreview.yaml": contextConfig("rules.md"), "rules.md": "rule one"})
	cfg, err := Load(filepath.Join(dir, ".tfreview.yaml"))
	require.NoError(t, err)
	require.Equal(t, "rule one", cfg.Aspects[0].Checks[0].Context[0].Body)

	// A verdict cached under the old rules must not be reused.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.md"), []byte("rule two"), 0o600))
	edited, err := Load(filepath.Join(dir, ".tfreview.yaml"))
	require.NoError(t, err)
	require.NotEqual(t, cfg.Digest, edited.Digest)
}

func TestContextFilesRejectPathsThatCouldLeak(t *testing.T) {
	outside := writeFiles(t, map[string]string{"secret.md": "do not send"})
	dir := writeFiles(t, map[string]string{"plan.json": "{}", "big.md": strings.Repeat("x", maxContextBytes+1)})
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "link.md")))
	for name, path := range map[string]string{
		"absolute":  filepath.Join(outside, "secret.md"),
		"parent":    "../secret.md",
		"symlink":   "link.md",
		"extension": "plan.json",
		"missing":   "nope.md",
		"too large": "big.md",
	} {
		cfgPath := filepath.Join(dir, ".tfreview.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte(contextConfig(path)), 0o600))
		_, err := Load(cfgPath)
		var ce *Error
		require.ErrorAs(t, err, &ce, name)
	}
}
