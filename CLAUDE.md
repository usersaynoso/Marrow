# Marrow: rules for agents

## Releases (standing rules)

Read [docs/releasing.md](docs/releasing.md) before any release. In short:

- **Every release goes out for every system at once**: Docker (amd64 and arm64), the Windows installer, the Mac app as a disk image (Apple silicon and Intel), Linux archives (amd64, arm64, arm) and the `.deb`, `.rpm` and `.apk` packages. Never publish for one platform alone, and never upload files by hand: pushing a `v0.1.x` tag makes the Release workflow build all of it.
- **The version stays at 0.1.x.** Bump only the last number. Never 0.2, never 1.0, unless the owner asks in so many words. Every release is a pre-release.
- The version file is `web/package.json`. With the commit-and-push skill, pass `--manifest web/package.json`.
- Release files are named for people, not build tools (`Marrow-0.1.3-macOS-Apple-Silicon.dmg`, never `darwin-arm64`). The names come from `deploy/packaging/release-files.sh`.
- Before tagging, run `internal/db/release-schema.sh v0.1.x` and commit what it writes, and see the update tests pass.
- No leftover build files: the workflow deletes Actions artifacts and caches after publishing; delete a local `dist/` after any rehearsal.
- A release is not finished until the GitHub release shows 13 files, is marked pre-release, and the Docker image has both architectures. Check, do not assume.

## Database changes

Everyone must be able to install a new version and just start it. Read "Changing the database" in [docs/development.md](docs/development.md) first.

- **Never edit, rename, renumber or remove a released migration.** Every one in `internal/db/migrations.lock` is released. Add a new numbered file instead.
- Add, do not take away: new tables, and new columns with a default.
- Removing or renaming a column or table takes two releases: stop using it in one, drop it in a later one.
- Every change needs rows in `internal/db/testdata/rows`, so that the update tests carry real data through it.
- No `BEGIN`, `COMMIT`, `PRAGMA` or `VACUUM` in a migration. All pending ones run in one transaction that Marrow controls.
- Any version updates straight to the newest. Never require a stop on the way.
- **Updating never needs a manual step.** Release notes must never tell people to do anything to the database, or to back it up first: Marrow does that itself.
- The same goes for settings, JSON columns, sealed secrets, files in the data folder and browser storage: read what older versions wrote, and fall back to the default for anything missing or unknown.

## Working here

- Build: `make all`. Go tests: `go test ./...`. Browser tests: `cd web && npx playwright test`.
- Never run a built `marrow` binary from the project folder to "check" it: it starts a server on the real `./data`. Use a copy of the data folder and another port (`MARROW_DATA_DIR`, `MARROW_ADDR`).
- The desktop app (`marrow desktop`: tray icon, start at sign-in) lives in `internal/desktop`. The Mac menu bar icon needs cgo, so the real Mac app is only built on a Mac (`make mac-app`, which the Release workflow runs on a Mac runner); a Mac binary cross-compiled from Linux has no icon.
- User-facing text is plain British English, with no em dashes.
- **Credits.** Every AI agent that works on Marrow is named under Settings, About, Credits. The list is `agents` in `web/src/lib/credits.ts`. Before you finish any piece of work, check your own model is on it (full name, then maker, such as `Claude Fable 5.2 (Anthropic)`) and add it if not. Never remove a name.
