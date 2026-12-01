package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ehles/svod/internal/app"
	"github.com/ehles/svod/internal/mapping"
)

// fixture writes a docs tree plus a config into a temp dir and returns
// the config path.
func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	tmp := t.TempDir()
	docs := filepath.Join(tmp, "docs")
	for rel, content := range files {
		abs := filepath.Join(docs, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfgFile := filepath.Join(tmp, "svod.yaml")
	cfg := "url: https://confluence.example.com\nspace: TST\nroot_page: 0\ndocs_dir: docs\n"
	if err := os.WriteFile(cfgFile, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgFile
}

// Front-matter written for another tool (a slide deck here) must not
// stop the plan: the page is there under its title and the foreign keys
// are reported as a warning.
func TestPrepareWarnsOnUnknownFrontMatter(t *testing.T) {
	cfgFile := fixture(t, map[string]string{
		"index.md":       "# Root\n",
		"slides/deck.md": "---\nauthor: Jane Doe\ndate: 2026-12-01\ntitle: Deck\npaging: Slide %d / %d\n---\n# Deck\n",
	})
	p, err := app.Prepare(app.Options{ConfigPath: cfgFile})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	var deck *mapping.Page
	for _, page := range p.Root.Flat() {
		if page.SourceFile == "slides/deck.md" {
			deck = page
		}
	}
	if deck == nil || deck.Title != "Deck" {
		t.Fatalf("deck page = %+v, want title Deck", deck)
	}
	want := "slides/deck.md: front-matter: unknown keys ignored: author, date, paging"
	if len(p.Warnings) != 1 || p.Warnings[0] != want {
		t.Errorf("warnings = %q, want [%s]", p.Warnings, want)
	}
}
