# Debrief: committing the working tree, the 23rd of December 2026

## What was done, and where

- **Repo:** `usersaynoso/Marrow`, branch `main`.
- **Commit:** `5d7f73c`, "Add download watching, queue controls, update check and tidy-up tools". 88 files, 9,018 insertions, 135 deletions.
- **How:** a sub-agent (Claude Sonnet, low effort) ran `~/.claude/skills/commit-and-push/scripts/commit-push-release.sh` once with `--no-release`. No version bump, no tag, no release. `web/package.json` stays at 0.1.2.
- **Checked afterwards by the main agent (Claude Fable 5.2):** `origin/main` is at `5d7f73c`, the tree was clean, no tag points at the commit, and the author is `Chris Taylor-Guest <airings.snug-0m@icloud.com>`.

The same session also wrote the GitHub wiki (16 pages, wiki commit `a47cd35`) and set the repository description. Neither is part of this commit.

## Checks run before the commit

All on the tree that was committed, all exit 0, run by the main agent:

- `go build ./...`
- `go vet ./...`
- `go test ./...`
- `cd web && npx tsc --noEmit -p .`

## The four questions

### 1. What was skipped

| Item | Fix |
| --- | --- |
| The browser tests (`make e2e`, `web/e2e`) were not run on this tree. | Run `make all` then `make e2e` before the next release. |
| The skill's `survey.sh` was skipped: it is written for the Cactus repos. | Nothing to fix. |
| The sub-agent did not repeat the build and test checks; it relied on the main agent's run. | Nothing to fix: see the list above. |

### 2. What was missed

| Item | Fix |
| --- | --- |
| The sub-agent only skimmed the new code it described: `internal/watch/`, `internal/update/`, `internal/download/control.go`, `internal/mediafiles/rename.go`, `internal/api/tidy_routes.go`, `internal/api/update_routes.go`. It did not read the new tests. | Before the release notes for the next version are written, read each of those and check the commit body's claims against the code. |
| Parts of the web diff were seen only in fragments: `web/src/pages/settings/Account.tsx`, `Phase2.tsx`, `Presets.tsx`, `SettingsPage.tsx`, `web/src/ui/media.tsx`, `web/src/lib/credits.ts`. | Same as above. |
| Whether the sub-agent's own model belongs in `agents` in `web/src/lib/credits.ts` was not settled. It committed and pushed, and changed no project code. | Done: the owner said to add it, and `Claude Sonnet 5.6 (Anthropic)` is now on the list. |

### 3. What was guessed

| Item | Fix |
| --- | --- |
| "Make copying addresses work over plain http" comes from the header of `web/src/lib/clipboard.ts` and its use in `web/src/pages/Calendar.tsx`. Other uses were not checked. | Grep for `clipboard` in `web/src` and confirm. |
| Every behaviour in the commit body was read from code and comments. None of it was run. | Exercise each on a copy of the data folder (`MARROW_DATA_DIR`, `MARROW_ADDR`), never on `./data`. |
| In the wiki, the log locations for the Linux package (the service's journal) and Docker (`docker logs marrow`) in the Installing page's table are inferred, not tested. | Check on a real install and correct the wiki page if wrong. |

### 4. What went wrong

- The sub-agent was launched in the background by the harness, not in the foreground as the standing rule asks. The main agent waited for its report and verified it before telling the owner. Nothing was lost.
- `.claude/launch.json` was committed. It runs `./bin/marrow` on `./data`, which is the thing `CLAUDE.md` says not to do for a check. Fix: point it at a copy of the data folder and another port, or remove it from the repository.
- The wiki leaves out watching a download before it has finished, because the feature was uncommitted when the wiki was written. It is now on `main` but not released. Fix: add a wiki page from `docs/watching.md` when the release carrying it is published.
