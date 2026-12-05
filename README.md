<p align="center"><img src="web/public/favicon.svg" width="96" alt="7router"></p>

# 7router

**7router is an [ai7](https://github.com/tokenine) fork of [7router-go](https://github.com/luqman-v1/9router-go)** — the high-throughput AI gateway in Go + Svelte, itself a port of [decolua/9router](https://github.com/decolua/9router). Everything is MIT licensed (see [LICENSE](LICENSE): © decolua and contributors, © Luqmanul Hakim).

This is **not** the upstream project — it is our own build, rebranded to fit the ai7 ecosystem. For full upstream documentation, see the [upstream README](https://github.com/luqman-v1/9router-go#readme).

## What's different in this fork

- Rebranded **7router** (dashboard UI + this repo) with the ai7 logo
- Published container: **`ghcr.io/tokenine/7router`**
  - tag `ai7` = rolling latest build
  - tags `ai7/<version>` = pinned releases
  - platforms: `linux/amd64` + `linux/arm64`
- `VERSION` stamped `<upstream-version>-ai7.N` for traceability (e.g. `1.9.18-exp.10-ai7.1`)
- Everything else intentionally tracks upstream: the Go module path and binary name (`7router-go`) are kept unchanged so upstream merges stay clean

## Branches

| Branch | Purpose |
|---|---|
| `main` | pristine mirror of upstream — do not commit here |
| `ai7` | **the fork**: 7router branding, ai7 logo, ghcr workflow (default branch — what gets built) |

## Upgrading from upstream

```sh
git fetch upstream && git push origin upstream/main:main   # fast-forward the mirror
git checkout ai7 && git rebase main                        # carry our small patch set
git push origin ai7                                        # triggers ghcr rebuild
```

Check [upstream CHANGELOG](https://github.com/luqman-v1/9router-go/blob/main/CHANGELOG.md) before bumping the deployed version.

## Deployed

- `archive-02` (192.168.1.87) — docker compose at `/opt/7router-go`, port **20130**, image `ghcr.io/tokenine/7router:ai7`

## License

MIT — © 2024-2026 decolua and contributors, © 2026 Luqmanul Hakim. Fork additions © tokenine.
