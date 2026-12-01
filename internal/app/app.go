// Package app hosts the shared svod pipeline: config → walk → parse →
// mapping → render → diff. CLI commands and the serve web UI both use it.
package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ehles/svod/internal/config"
	"github.com/ehles/svod/internal/mapping"
	"github.com/ehles/svod/internal/parse"
	"github.com/ehles/svod/internal/planner"
	"github.com/ehles/svod/internal/render"
	"github.com/ehles/svod/internal/state"
	"github.com/ehles/svod/internal/walk"
)

// Options are the shared command options.
type Options struct {
	ConfigPath string
	Insecure   bool
}

// Pipeline is one prepared run: everything short of acting.
type Pipeline struct {
	Cfg      *config.Config
	Root     *mapping.Page
	Actions  []*planner.Action
	Prunes   []*planner.Prune
	State    *state.State
	Rendered map[string]render.Result
	Warnings []string
}

// Prepare loads the config, walks the docs tree and diffs it against
// the state file. No network access.
func Prepare(opts Options) (*Pipeline, error) {
	cfg, err := config.Load(opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	if opts.Insecure {
		fmt.Fprintln(os.Stderr, "warning: TLS verification disabled (--insecure)")
	}
	walkRoot, err := walk.Walk(cfg.DocsPath(), cfg.Exclude)
	if err != nil {
		return nil, err
	}

	p := &Pipeline{Cfg: cfg}
	docs := map[string]*parse.Doc{}
	for _, f := range CollectFiles(walkRoot) {
		raw, err := os.ReadFile(filepath.Join(cfg.DocsPath(), f))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f, err)
		}
		doc, err := parse.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		docs[f] = doc
		if unknown := slices.Sorted(maps.Keys(doc.Meta.Extra)); len(unknown) > 0 {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s: front-matter: unknown keys ignored: %s", f, strings.Join(unknown, ", ")))
		}
	}

	pageRoot, err := mapping.Build(walkRoot, docs, HumanizeBase(cfg.DocsDir))
	if err != nil {
		return nil, err
	}

	st, err := state.Load(cfg.StatePath())
	if err != nil {
		return nil, err
	}

	linkTitles := BuildLinkTitles(pageRoot)
	rendered := map[string]render.Result{}
	for _, page := range pageRoot.Flat() {
		res, err := RenderPage(cfg, page, linkTitles, &p.Warnings)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", page.RelPath, err)
		}
		rendered[page.RelPath] = res
	}
	p.Root = pageRoot
	p.Rendered = rendered
	p.State = st
	p.Actions, p.Prunes = planner.Plan(pageRoot, rendered, st)
	return p, nil
}

// CollectFiles returns every md relpath in the walk tree.
func CollectFiles(n *walk.Node) []string {
	var out []string
	if n.Index != "" {
		out = append(out, n.Index)
	}
	out = append(out, n.Files...)
	for _, d := range n.Dirs {
		out = append(out, CollectFiles(d)...)
	}
	return out
}

// BuildLinkTitles maps relpaths to page titles for link resolution:
// every file page key and every directory page key (plus the index-file
// key when a dir page is backed by README.md/index.md).
func BuildLinkTitles(root *mapping.Page) map[string]string {
	titles := map[string]string{}
	for _, p := range root.Flat() {
		titles[p.RelPath] = p.Title
		if p.IsDir && p.SourceFile != "" {
			titles[p.SourceFile] = p.Title
		}
	}
	return titles
}

// RenderPage renders one page: a real document or a directory auto-listing.
func RenderPage(cfg *config.Config, page *mapping.Page, linkTitles map[string]string, warnings *[]string) (render.Result, error) {
	pageDir := "."
	if page.SourceFile != "" {
		pageDir = path.Dir(page.SourceFile)
	} else if page.RelPath != "." {
		pageDir = page.RelPath
	}

	resolveAttachment := func(src string) (name, absPath, sha string, ok bool) {
		clean := strings.ReplaceAll(src, "\\", "/")
		abs := filepath.Join(cfg.DocsPath(), filepath.FromSlash(path.Clean(path.Join(pageDir, clean))))
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() {
			return "", "", "", false
		}
		content, err := os.ReadFile(abs)
		if err != nil {
			return "", "", "", false
		}
		sum := sha256.Sum256(content)
		return path.Base(clean), abs, hex.EncodeToString(sum[:]), true
	}

	if page.Doc == nil {
		var children []render.AutoListingChild
		for _, c := range page.Children {
			children = append(children, AutoChild(c))
		}
		return render.Result{Storage: render.AutoListing(children)}, nil
	}

	opts := render.Options{
		PageTitle:         page.Title,
		FileRel:           page.SourceFile,
		TOC:               page.Doc.Meta.TOC,
		LinkTitle:         func(rel string) (string, bool) { t, ok := linkTitles[rel]; return t, ok },
		ResolveAttachment: resolveAttachment,
		Warnings:          warnings,
	}
	return render.Render(opts, page.Doc.Body)
}

// AutoChild converts a mapping page to an auto-listing entry.
func AutoChild(p *mapping.Page) render.AutoListingChild {
	c := render.AutoListingChild{Title: p.Title}
	for _, ch := range p.Children {
		c.Children = append(c.Children, AutoChild(ch))
	}
	return c
}

// HumanizeBase turns the docs_dir config value into a root page title.
func HumanizeBase(dir string) string {
	base := path.Base(strings.TrimSuffix(filepath.ToSlash(dir), "/"))
	if base == "." || base == "/" {
		return "Docs"
	}
	return mapping.Humanize(base)
}

// VersionMessage mimics CONCEPT.md: "svod: <git short sha>".
func VersionMessage(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--short", "HEAD")
	if out, err := cmd.Output(); err == nil {
		sha := strings.TrimSpace(string(out))
		if sha != "" {
			return "svod: " + sha
		}
	}
	return fmt.Sprintf("svod: push %s", time.Now().UTC().Format("2006-01-02T15:04Z"))
}
