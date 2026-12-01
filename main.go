// svod mirrors a tree of Markdown files to Confluence Data Center
// pages. See CONCEPT.md for the design.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ehles/svod/internal/app"
	"github.com/ehles/svod/internal/client"
	"github.com/ehles/svod/internal/config"
	"github.com/ehles/svod/internal/dump"
	"github.com/ehles/svod/internal/mapping"
	"github.com/ehles/svod/internal/planner"
	"github.com/ehles/svod/internal/pusher"
	"github.com/ehles/svod/internal/server"
	"github.com/ehles/svod/internal/ui"
)

// version is the single source of truth for the CLI version; kept in
// sync with git tags (vX.Y.Z).
const version = "1.0.0"

func usage() {
	fmt.Fprint(os.Stderr, `svod — Markdown tree → Confluence Data Center pages

Usage:
  svod plan              show the action tree without writing anything
  svod push              apply: create/update/move pages and attachments
  svod serve             local web UI: live plan, push from the browser
  svod dump <page-id>    export a Confluence page subtree to markdown
  svod render <file.md>  print the storage format of one page (debug)
  svod version           print the version

Flags:
  -c, --config path         config file (default svod.yaml)
  --insecure                skip TLS verification (stands only)
  -v, --verbose             more output

Push flags:
  --prune                   archive orphaned pages (trash if archive API missing)
  --prune-delete            delete orphaned pages permanently (trash + purge)
  --adopt                   bind existing pages by title under the expected
                            parent instead of creating duplicates

Renames are detected automatically (source hash match) and turned into
page moves, preserving page history and comments.

Auth: SVOD_TOKEN env var (Confluence PAT, sent as Bearer).
`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "plan":
		err = cmdPlan(os.Args[2:])
	case "push":
		err = cmdPush(os.Args[2:])
	case "serve":
		err = cmdServe(os.Args[2:])
	case "dump":
		err = cmdDump(os.Args[2:])
	case "render":
		err = cmdRender(os.Args[2:])
	case "version", "--version", "-V":
		fmt.Println("svod", version)
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "svod: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "svod:", err)
		os.Exit(1)
	}
}

type globalFlags struct {
	configPath string
	insecure   bool
	verbose    bool
}

func parseGlobalArgs(args []string, extra func(*flag.FlagSet)) (*globalFlags, []string, error) {
	g := &globalFlags{}
	fs := flag.NewFlagSet("svod", flag.ContinueOnError)
	fs.StringVar(&g.configPath, "config", "svod.yaml", "config file")
	fs.StringVar(&g.configPath, "c", "svod.yaml", "config file (shorthand)")
	fs.BoolVar(&g.insecure, "insecure", false, "skip TLS verification")
	fs.BoolVar(&g.verbose, "verbose", false, "more output")
	fs.BoolVar(&g.verbose, "v", false, "more output (shorthand)")
	if extra != nil {
		extra(fs)
	}
	fs.Usage = func() { usage() }
	if err := fs.Parse(args); err != nil {
		return nil, nil, err
	}
	return g, fs.Args(), nil
}

func (g *globalFlags) appOptions() app.Options {
	return app.Options{ConfigPath: g.configPath, Insecure: g.insecure}
}

// cmdRender prints the storage format of one page, resolved like push
// would (links, attachments) — handy for the Confluence source editor.
func cmdRender(args []string) error {
	g, rest, err := parseGlobalArgs(args, nil)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return fmt.Errorf("render takes exactly one file path relative to the docs root")
	}
	p, err := app.Prepare(g.appOptions())
	if err != nil {
		return err
	}
	for _, page := range p.Root.Flat() {
		if page.SourceFile != rest[0] {
			continue
		}
		res, err := app.RenderPage(p.Cfg, page, app.BuildLinkTitles(p.Root), &[]string{})
		if err != nil {
			return err
		}
		fmt.Println(res.Storage)
		for _, att := range res.Attachments {
			fmt.Fprintf(os.Stderr, "attachment: %s (%s, sha256 %s…)\n", att.Name, att.Source, att.SHA256[:8])
		}
		return nil
	}
	return fmt.Errorf("%s is not part of the page tree (see svod plan)", rest[0])
}

func cmdPlan(args []string) error {
	g, rest, err := parseGlobalArgs(args, nil)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("plan takes no positional arguments")
	}
	p, err := app.Prepare(g.appOptions())
	if err != nil {
		return err
	}
	printWarnings(p.Warnings)
	printPlan(p)
	return nil
}

func cmdPush(args []string) error {
	var prune, pruneDelete, adopt bool
	g, rest, err := parseGlobalArgs(args, func(fs *flag.FlagSet) {
		fs.BoolVar(&prune, "prune", false, "archive orphaned pages")
		fs.BoolVar(&pruneDelete, "prune-delete", false, "delete orphaned pages permanently")
		fs.BoolVar(&adopt, "adopt", false, "bind existing pages by title under the expected parent")
	})
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("push takes no positional arguments")
	}
	if prune && pruneDelete {
		return fmt.Errorf("--prune and --prune-delete are mutually exclusive")
	}
	mode := pusher.PruneNone
	if pruneDelete {
		mode = pusher.PruneDelete
	} else if prune {
		mode = pusher.PruneArchive
	}
	token := os.Getenv("SVOD_TOKEN")
	if token == "" {
		return fmt.Errorf("SVOD_TOKEN is not set (Confluence PAT)")
	}
	p, err := app.Prepare(g.appOptions())
	if err != nil {
		return err
	}
	if err := p.Cfg.ValidatePush(); err != nil {
		return err
	}
	printWarnings(p.Warnings)

	cl, err := client.New(client.Options{
		BaseURL:  p.Cfg.URL,
		Token:    token,
		CAFile:   p.Cfg.CAFile,
		Insecure: g.insecure,
	})
	if err != nil {
		return err
	}

	var log pusher.Log = func(format string, args ...any) {
		styledLogLine(fmt.Sprintf(format, args...))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	opts := pusher.Options{PruneMode: mode, Adopt: adopt}
	stats, err := pusher.Push(ctx, cl, p.Cfg.Space, pusher.FormatRootPage(p.Cfg.RootPage), p.Actions, p.Prunes, p.State, p.Cfg.StatePath(), app.VersionMessage(p.Cfg.Dir), opts, log)
	if err != nil {
		printPrunes(p.Prunes, mode)
		return err
	}
	summary := ui.StyleOK.Render("pushed") + " " +
		ui.StyleCount.Render(fmt.Sprint(stats.Created+stats.Updated+stats.Moved+stats.Noop)) + " pages: " +
		ui.StyleCount.Render(fmt.Sprint(stats.Created)) + " created, " +
		ui.StyleCount.Render(fmt.Sprint(stats.Updated)) + " updated"
	if stats.Moved > 0 {
		summary += ", " + ui.StyleCount.Render(fmt.Sprint(stats.Moved)) + " moved"
	}
	if stats.Adopted > 0 {
		summary += ", " + ui.StyleCount.Render(fmt.Sprint(stats.Adopted)) + " adopted"
	}
	summary += ", " + ui.StyleCount.Render(fmt.Sprint(stats.Noop)) + " unchanged" +
		", " + ui.StyleCount.Render(fmt.Sprint(stats.Attachments)) + " attachments"
	if stats.Pruned > 0 {
		summary += ", " + ui.StyleCount.Render(fmt.Sprint(stats.Pruned)) + " pruned"
	}
	summary += " " + ui.StyleDim.Render("(state: "+p.Cfg.StatePath()+")")
	fmt.Println(summary)
	if mode == pusher.PruneNone {
		printPrunes(p.Prunes, mode)
	}
	return nil
}

// cmdServe runs the local web UI.
func cmdServe(args []string) error {
	listen := "127.0.0.1:4321"
	g, rest, err := parseGlobalArgs(args, func(fs *flag.FlagSet) {
		fs.StringVar(&listen, "listen", listen, "listen address")
	})
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("serve takes no positional arguments")
	}
	token := os.Getenv("SVOD_TOKEN")
	if token == "" {
		ui.Fwarn(os.Stderr, "SVOD_TOKEN is not set: the UI will run read-only (plan/preview) until you restart with a token")
	}
	srv := server.New(server.Deps{
		AppOpts: g.appOptions(),
		Token:   token,
		Version: version,
	})
	fmt.Println(ui.StyleOK.Render("svod serve") + " → " + ui.StyleTitle.Render("http://"+listen))
	return srv.ListenAndServe(listen)
}

// cmdDump exports a Confluence page subtree into a markdown tree.
func cmdDump(args []string) error {
	into := "dump"
	g, rest, err := parseGlobalArgs(args, func(fs *flag.FlagSet) {
		fs.StringVar(&into, "into", into, "target directory")
	})
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return fmt.Errorf("dump takes exactly one page id")
	}
	token := os.Getenv("SVOD_TOKEN")
	if token == "" {
		return fmt.Errorf("SVOD_TOKEN is not set (Confluence PAT)")
	}
	cfg, err := config.Load(g.configPath)
	if err != nil {
		return err
	}
	if cfg.URL == "" {
		return fmt.Errorf("config: url is required for dump")
	}
	cl, err := client.New(client.Options{BaseURL: cfg.URL, Token: token, CAFile: cfg.CAFile, Insecure: g.insecure})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	logf := func(format string, a ...any) { fmt.Printf(format+"\n", a...) }
	fmt.Println(ui.StyleDim.Render("svod dump " + rest[0] + " → " + into))
	return dump.Run(ctx, cl, rest[0], into, logf)
}

// styledLogLine colors a push log line by its action prefix.
func styledLogLine(line string) {
	switch {
	case strings.HasPrefix(line, "+ "):
		fmt.Println(ui.StyleCreate.Render("+") + " " + line[2:])
	case strings.HasPrefix(line, "~ "):
		fmt.Println(ui.StyleUpdate.Render("~") + " " + line[2:])
	case strings.HasPrefix(line, "> "):
		fmt.Println(ui.StyleMove.Render(">") + " " + line[2:])
	case strings.HasPrefix(line, "± "):
		fmt.Println(ui.StyleAdopt.Render("±") + " " + line[2:])
	case strings.HasPrefix(line, "- "):
		fmt.Println(ui.StylePrune.Render(line))
	case strings.HasPrefix(line, "= "):
		fmt.Println(ui.StyleNoop.Render(line))
	case strings.HasPrefix(line, "  attach "), strings.HasPrefix(line, "  adopt "):
		fmt.Println(ui.StyleAttach.Render(line))
	default:
		fmt.Println(line)
	}
}

func printWarnings(warnings []string) {
	for _, w := range warnings {
		ui.Fwarn(os.Stderr, "%s", w)
	}
}

// printPlan renders the action tree with lipgloss styling.
func printPlan(p *app.Pipeline) {
	target := p.Cfg.URL + " " + p.Cfg.Space
	if p.Cfg.RootPage != 0 {
		target += fmt.Sprintf(" under page %d", p.Cfg.RootPage)
	}
	fmt.Println(ui.StyleDim.Render("svod plan → " + target))

	byPath := map[string]*planner.Action{}
	for _, a := range p.Actions {
		byPath[a.Page.RelPath] = a
	}

	var walk func(page *mapping.Page, prefix string, guide string)
	walk = func(page *mapping.Page, prefix, guide string) {
		fmt.Println(planLine(prefix+guide, page, byPath[page.RelPath]))
		childPrefix := prefix
		switch guide {
		case ui.GuideBranch:
			childPrefix = prefix + ui.GuideVert
		case ui.GuideLast:
			childPrefix = prefix + ui.GuideSpace
		}
		for i, c := range page.Children {
			g := ui.GuideBranch
			if i == len(page.Children)-1 {
				g = ui.GuideLast
			}
			walk(c, childPrefix, g)
		}
	}
	walk(p.Root, "", "")

	nCreate, nUpdate, nMove, nNoop := 0, 0, 0, 0
	for _, a := range p.Actions {
		switch a.Kind {
		case planner.Create:
			nCreate++
		case planner.Update:
			nUpdate++
		case planner.Move:
			nMove++
		case planner.Noop:
			nNoop++
		}
	}
	fmt.Println(ui.StyleDim.Render("plan: ") +
		ui.StyleCount.Render(fmt.Sprintf("%d to create", nCreate)) +
		ui.StyleDim.Render(" · ") +
		ui.StyleCount.Render(fmt.Sprintf("%d to update", nUpdate)) +
		ui.StyleDim.Render(" · ") +
		ui.StyleCount.Render(fmt.Sprintf("%d to move", nMove)) +
		ui.StyleDim.Render(" · ") +
		ui.StyleCount.Render(fmt.Sprintf("%d unchanged", nNoop)))
	if len(p.Prunes) > 0 {
		fmt.Println(ui.StylePrune.Render(fmt.Sprintf("%d prune candidates (push --prune archives, --prune-delete removes):", len(p.Prunes))))
		for _, pr := range p.Prunes {
			fmt.Println("  " + ui.StylePrune.Render("-") + " " + ui.StyleDim.Render(pr.Rel) + " " + ui.StyleDim.Render("(page "+pr.PageState.PageID+")"))
		}
	}
}

// planLine formats one tree entry: guides, icon, bold title, dim relpath,
// badges (update reason, attachment ops).
func planLine(guides string, page *mapping.Page, a *planner.Action) string {
	icon := ui.StyleTitle.Render("?")
	titleStyle := ui.StyleTitle
	switch {
	case a == nil:
	case a.Kind == planner.Create:
		icon = ui.StyleCreate.Render("+")
	case a.Kind == planner.Update:
		icon = ui.StyleUpdate.Render("~")
	case a.Kind == planner.Move:
		icon = ui.StyleMove.Render(">")
	case a.Kind == planner.Noop:
		icon = ui.StyleNoop.Render("=")
		titleStyle = ui.StyleNoop
	}
	parts := []string{}
	if guides != "" {
		parts = append(parts, ui.StyleDim.Render(guides))
	}
	parts = append(parts, icon)
	parts = append(parts, titleStyle.Render(page.Title))
	rel := page.RelPath
	if page.SourceFile != "" && page.SourceFile != rel {
		rel = page.SourceFile
	}
	parts = append(parts, ui.StyleDim.Render(rel))
	if a != nil {
		if a.Reason != "" && (a.Kind == planner.Update || a.Kind == planner.Move) {
			style := ui.StyleUpdate
			if a.Kind == planner.Move {
				style = ui.StyleMove
			}
			parts = append(parts, style.Render(a.Reason))
		}
		for _, op := range a.Attach {
			parts = append(parts, ui.StyleAttach.Render("attach "+op.Name))
		}
	}
	return strings.Join(parts, " ")
}

// printPrunes reports leftover prune candidates: as a hint when pruning
// is disabled, as unexecuted work after a failed push.
func printPrunes(prunes []*planner.Prune, mode pusher.PruneMode) {
	for _, pr := range prunes {
		if mode == pusher.PruneNone {
			ui.Fwarn(os.Stderr, "%s (page %s) has no source file; run push --prune to archive or --prune-delete to remove", pr.Rel, pr.PageState.PageID)
		} else {
			ui.Fwarn(os.Stderr, "%s (page %s) was not pruned due to an earlier error", pr.Rel, pr.PageState.PageID)
		}
	}
}
