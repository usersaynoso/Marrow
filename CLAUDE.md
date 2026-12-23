# Marrow: rules for agents

## Releases (standing rules)

Read [docs/releasing.md](docs/releasing.md) before any release. In short:

- **Every release goes out for every system at once**: Docker (amd64 and arm64), Windows, Mac (Apple silicon and Intel), Linux archives (amd64, arm64, arm) and the `.deb`, `.rpm` and `.apk` packages. Never publish for one platform alone, and never upload files by hand: pushing a `v0.1.x` tag makes the Release workflow build all of it.
- **The version stays at 0.1.x.** Bump only the last number. Never 0.2, never 1.0, unless the owner asks in so many words. Every release is a pre-release.
- The version file is `web/package.json`. With the commit-and-push skill, pass `--manifest web/package.json`.
- Release files are named for people, not build tools (`Marrow-0.1.3-macOS-Apple-Silicon.tar.gz`, never `darwin-arm64`). The names come from `deploy/packaging/release-files.sh`.
- No leftover build files: the workflow deletes Actions artifacts and caches after publishing; delete a local `dist/` after any rehearsal.
- A release is not finished until the GitHub release shows 13 files, is marked pre-release, and the Docker image has both architectures. Check, do not assume.

## Working here

- Build: `make all`. Go tests: `go test ./...`. Browser tests: `cd web && npx playwright test`.
- Never run a built `marrow` binary from the project folder to "check" it: it starts a server on the real `./data`. Use a copy of the data folder and another port (`MARROW_DATA_DIR`, `MARROW_ADDR`).
- User-facing text is plain British English, with no em dashes.
