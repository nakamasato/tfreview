package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}
	return dir
}

func TestLoadCommentTemplates(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		".tfreview.yaml": "comment:\n  template_file: c.tmpl\n  approve_template_file: a.tmpl\n",
		"c.tmpl":         "comment {{.Score}}",
		"a.tmpl":         "approve",
	})
	cfg, err := Load(filepath.Join(dir, ".tfreview.yaml"))
	require.NoError(t, err)
	require.Equal(t, "comment {{.Score}}", cfg.Comment.Template)
	require.Equal(t, "approve", cfg.Comment.ApproveTemplate)
}

func TestLoadCommentTemplatesDefaultToBuiltin(t *testing.T) {
	dir := writeFiles(t, map[string]string{".tfreview.yaml": "language: en\n"})
	cfg, err := Load(filepath.Join(dir, ".tfreview.yaml"))
	require.NoError(t, err)
	require.Empty(t, cfg.Comment.Template)
	require.Empty(t, cfg.Comment.ApproveTemplate)
}

func TestCommentTemplatePathMustStayInsideConfigDir(t *testing.T) {
	outside := writeFiles(t, map[string]string{"secret.txt": "do not publish"})
	dir := writeFiles(t, nil)
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.tmpl")))

	for name, path := range map[string]string{
		"absolute": filepath.Join(outside, "secret.txt"),
		"parent":   "../" + filepath.Base(outside) + "/secret.txt",
		"symlink":  "link.tmpl",
	} {
		cfgPath := filepath.Join(dir, ".tfreview.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte("comment:\n  template_file: "+path+"\n"), 0o600))
		_, err := Load(cfgPath)
		var ce *Error
		require.ErrorAs(t, err, &ce, name)
		require.NotContains(t, err.Error(), "do not publish", name)
	}
}

// loadConfig answers a missing config with the built-in defaults, so a missing
// template must not look like a missing config.
func TestMissingTemplateIsNotAMissingConfig(t *testing.T) {
	dir := writeFiles(t, map[string]string{".tfreview.yaml": "comment:\n  template_file: nope.tmpl\n"})
	_, err := Load(filepath.Join(dir, ".tfreview.yaml"))
	require.Error(t, err)
	require.False(t, errors.Is(err, os.ErrNotExist))
	require.Contains(t, err.Error(), "comment.template_file")
}

func TestCommentTemplateSizeLimit(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		".tfreview.yaml": "comment:\n  template_file: big.tmpl\n",
		"big.tmpl":       strings.Repeat("x", maxTemplateBytes+1),
	})
	_, err := Load(filepath.Join(dir, ".tfreview.yaml"))
	require.ErrorContains(t, err, "larger than")
}
