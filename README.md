# satchel-registry

The public skill catalogue and static web directory for [satchel](https://github.com/richardcase/satchel), hosted on GitHub Pages at:

- **Web Directory:** https://richardcase.github.io/satchel-registry/
- **API v1 Endpoint:** https://richardcase.github.io/satchel-registry/v1/index.json
- **Summary Metadata:** https://richardcase.github.io/satchel-registry/v1/meta.json

## API Contract

This registry strictly implements the **Satchel Registry API v1** contract defined in [`richardcase/satchel/docs/registry-api.md`](https://github.com/richardcase/satchel/blob/main/docs/registry-api.md).

## How Indexing Works

A daily GitHub Actions workflow (`publish.yml`) runs `cmd/indexer`, which:

1. Indexes every curated repository listed in `sources.toml` (`curated: true`).
2. Runs automated GitHub discovery for public, non-fork, non-archived repositories publishing valid `SKILL.md` files with at least 25 stars (`curated: false`), excluding anything in `blocklist.toml`.
3. Skips tarball downloads when a repository's default-branch HEAD SHA has not changed since the previous run.
4. Retains last-known-good skills across transient network/rate-limit errors (evicting immediately on confirmed 404/archived repos, or after 3 consecutive transient failures).
5. Validates every `SKILL.md` against satchel's frontmatter and path-safety rules and validates the output against the API v1 contract before publishing to GitHub Pages.

## Submitting a Skill Repository

- **Web UI:** Click **+ Submit a Skill** at https://richardcase.github.io/satchel-registry/.
- **GitHub Issue:** Open a [Submit a skill repository](https://github.com/richardcase/satchel-registry/issues/new?template=submit-repo.yml) issue — CI automatically scans and reports the discovered skills.
- **Pull Request:** Add a `[[repo]]` entry to `sources.toml` and open a PR — CI validates the repository automatically.

## Disclaimer

Skills indexed by this registry are published by third parties. Neither `satchel` nor `satchel-registry` audits or endorses them, and neither is responsible for any damage, data loss, or unintended behaviour they may cause. Always inspect a skill's repository before installing or using it.

## Development

```bash
make test        # go test -race -cover ./...
make lint        # golangci-lint run
make index       # build dist/ locally (set GITHUB_TOKEN to avoid rate limits)
make serve       # preview dist/ at http://localhost:8080
```

## License

Apache-2.0 — see [LICENSE](LICENSE).
