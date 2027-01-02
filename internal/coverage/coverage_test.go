package coverage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func put(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
}

func TestScan(t *testing.T) {
	d := t.TempDir()
	put(t, filepath.Join(d, "root/main.tf"), `
resource "acme_bucket" "a" {}
resource "acme_bucket" "b" {}
module "local" {
  source = "../mod"
}
module "remote" {
  source = "git::https://example.com/acme/widgets.git//mod?ref=v1"
}
# module "off" {
#   source = "../unused"
# }
resource "acme_item" "x" {
  provisioner "file" {
    source = "../notamodule"
  }
}
`)
	put(t, filepath.Join(d, "mod/main.tf"), `resource "acme_bucket" "c" {}
resource "acme_queue" "q" {}
`)
	put(t, filepath.Join(d, "mod/sub/main.tf"), `resource "acme_never" "n" {}`)
	put(t, filepath.Join(d, "unused/main.tf"), `resource "acme_off" "o" {}`)
	put(t, filepath.Join(d, "notamodule/main.tf"), `resource "acme_nope" "p" {}`)

	root := filepath.Join(d, "root")
	res, err := Scan([]string{root + "/"})
	require.NoError(t, err)

	require.Equal(t, []Row{
		{Count: 3, Type: "acme_bucket", Roots: []string{root}},
		{Count: 1, Type: "acme_item", Roots: []string{root}},
		{Count: 1, Type: "acme_queue", Roots: []string{root}},
	}, res.Rows)
	require.Equal(t, []Skipped{{Dir: root, Source: "git::https://example.com/acme/widgets.git//mod?ref=v1"}}, res.Skipped)
}

func TestScanMissingRoot(t *testing.T) {
	_, err := Scan([]string{filepath.Join(t.TempDir(), "nope")})
	require.Error(t, err)
}
