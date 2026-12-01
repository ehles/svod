# svod

Publish a Markdown directory to Confluence Data Center. Directories become pages, files become child pages, and subsequent runs update only what changed.

## CLI and configuration

Install with Go:

```sh
go install github.com/ehles/svod@latest
```

From a fresh checkout, try the [example project](example/) without a token:

```sh
svod plan --config example/svod.yaml
# plan: 7 to create · 0 to update · 0 to move · 0 unchanged
```

The plan compares the Markdown tree with the local state file. It runs offline, so edits made directly in Confluence are outside its scope.

Create `svod.yaml` in your project. Set `root_page` to the ID of the Confluence page that should contain the published tree. Relative paths are resolved from the config directory.

```yaml
url: https://confluence.example.com
space: DOC
root_page: 123456789
docs_dir: docs
exclude: ["**/draft/**"]
```

Run `svod plan` to preview changes. Set `SVOD_TOKEN` to your Confluence personal access token before running `push` or `dump`. If your instance uses a private certificate authority, set `ca_file` to its PEM file. A relative `ca_file` starts at the config directory. The `SVOD_CA` environment variable overrides this setting and resolves relative paths from the working directory.

| Command | Purpose |
| --- | --- |
| `svod plan` | Preview the page tree and pending changes locally. |
| `svod push` | Publish pages, attachments, and labels. |
| `svod serve` | Browse the plan, preview pages, and confirm a push from the local web UI. |
| `svod render index.md` | Print one page in storage format. The path is relative to `docs_dir`. |
| `svod dump --into docs <page-id>` | Export a Confluence subtree and its attachments to Markdown. |

By default, `push` reports pages whose source disappeared. Use `--prune` to archive them (or move them to trash if archiving is unavailable), or `--prune-delete` to delete them permanently. Use `--adopt` to match existing pages by title under the expected parent.

Keep `svod.state.json` with the docs so subsequent runs recognize published pages. Override its location with `state_file`.

## Page mapping

- Each directory gets one page. Its content comes from `README.md`, then `index.md` if present, or a generated list of children. Other Markdown files become child pages.
- A page takes its title from the front-matter `title`, the first Markdown H1, or the formatted file name, in that order. A matching first H1 is omitted from the body.
- Siblings with an explicit `weight` come first, in ascending order. Ties and unweighted siblings follow natural file-name order. A numeric prefix such as `02-` affects ordering and is stripped from the title.
- Front matter supports `title`, `labels`, `weight`, and `toc`. Unknown keys produce a warning. Invalid values for supported keys stop the run.
- A file and directory with the same base name (for example, `guide.md` and `guide/`) cause a mapping error.

## Markdown conversion

| Source | Confluence output |
| --- | --- |
| Headings, paragraphs, emphasis, strikethrough, inline code, quotes, lists, tables | Corresponding storage-format elements |
| Task lists | Interactive checkboxes |
| Fenced code | Code macro with the block language |
| PlantUML blocks | PlantUML macro where the app is installed |
| Alerts and containers such as `> [!NOTE]` and `:::note` | Info, tip, note, or warning panels |
| `<details>` with `<summary>` | Expand macro with the summary as its title |
| Other raw HTML | Escaped text |
| Local images | Page attachments referenced by image elements |
| Relative Markdown file or directory links | Links to the mapped pages. Local anchor fragments are dropped with a warning. |
| External links | Ordinary hyperlinks |
| Front-matter `toc: true` | Table of contents macro |

## Architecture

1. `walk` discovers source files under `docs_dir` and applies exclusions. `parse` reads front matter and page content.
2. `mapping` builds the page hierarchy. `render` resolves links and images against it and produces Confluence storage format.
3. `planner` compares rendered pages and source hashes with the IDs and hashes in `state`. The CLI and web UI use the same plan.
4. `pusher` applies changes through the Confluence REST `client`, processing parents before children. It records page IDs and attachment hashes for the next run.
