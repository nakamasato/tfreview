package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCoverageCmdWritesTSVToStdout(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.tf"), []byte("resource \"acme_bucket\" \"a\" {}\nmodule \"m\" {\n  source = \"acme/widgets/aws\"\n}\n"), 0o644))

	var stdout, stderr bytes.Buffer
	cmd := newCoverageCmd()
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{root})
	require.NoError(t, cmd.Execute())

	require.Equal(t, "1\tacme_bucket\t"+root+"\n", stdout.String())
	require.Contains(t, stderr.String(), "skipped non-local module source \"acme/widgets/aws\"")
}
