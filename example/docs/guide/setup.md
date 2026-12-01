## Setup

Install the tool with go:

```bash
go install github.com/ehles/svod@latest
```

> [!NOTE]
> The binary is self-contained: no runtime dependencies, CGO disabled.

:::tip
Pin a version in CI: `go install github.com/ehles/svod@v1.0.0`.
:::

<details>
<summary>Manual installation</summary>

1. Run `go build .` in a checkout of the repository
2. Put the resulting binary on your `PATH`

</details>

Checklist:

- [x] Go 1.27.3+ installed
- [ ] Confluence PAT created

> [!WARNING]
> `--prune-delete` removes pages permanently; prefer `--prune`.

See also the [FAQ](01-faq.md).
