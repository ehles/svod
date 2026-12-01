package walk_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ehles/svod/internal/walk"
)

func writeTree(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		abs := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestIndexDetectionAndExcludes(t *testing.T) {
	root := writeTree(t,
		"index.md",
		"README.md",
		"a.md",
		"guide/README.md",
		"guide/g.md",
		"guide/index.md",
		"draft/x.md",
		"deep/draft/y.md",
		"nested/keep.md",
		"img/logo.png", // non-md ignored
	)
	n, err := walk.Walk(root, []string{"**/draft/**", "nested"})
	if err != nil {
		t.Fatal(err)
	}
	if n.Index != "README.md" {
		t.Errorf("root index: got %q, want README.md (README wins)", n.Index)
	}
	if len(n.Files) != 1 || n.Files[0] != "a.md" {
		t.Errorf("root files: %v", n.Files)
	}
	var guide *walk.Node
	for _, d := range n.Dirs {
		if d.Rel == "guide" {
			guide = d
		}
	}
	if guide == nil {
		t.Fatal("guide dir not found")
	}
	if guide.Index != "guide/README.md" {
		t.Errorf("guide index: got %q, want guide/README.md", guide.Index)
	}
	if len(guide.Files) != 1 || guide.Files[0] != "guide/g.md" {
		t.Errorf("guide files: %v (index.md must not appear)", guide.Files)
	}
	for _, d := range n.Dirs {
		if d.Rel == "nested" || d.Rel == "draft" {
			t.Errorf("excluded dir %s present", d.Rel)
		}
	}
}

func TestNoIndex(t *testing.T) {
	root := writeTree(t, "api/v1.md", "api/v2.md")
	n, err := walk.Walk(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n.Index != "" {
		t.Errorf("unexpected index %q", n.Index)
	}
}
