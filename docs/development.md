# Development

## Layout

```
cmd/marrow        the server (also accepts the marrowctl commands)
cmd/marrowctl     the command-line tool
internal/         the Go packages, one per concern
web/              the React interface, embedded into the binary
deploy/           Dockerfile, compose file, systemd unit, packaging
docs/             these pages
```

## Building

Needs Go 1.27 and Node 24.

```bash
make all
```

That builds the web app into `web/dist` and then both binaries into `bin/`. `make build` rebuilds just the binaries. A build has no Trakt unless `TRAKT_CLIENT_ID`, the client ID of a Trakt app, is set in the environment when it is built. There is no setting for it afterwards.

For work on the interface, run the server and Vite side by side. Vite proxies API calls to the server:

```bash
MARROW_DATA_DIR=./data MARROW_DEV_CORS=http://localhost:5173 ./bin/marrow
```

```bash
cd web && npm run dev
```

## Tests

```bash
make test
```

```bash
make race
```

The browser tests need the binary and a browser:

```bash
cd web && npx playwright install chromium
```

```bash
make e2e
```

They start `bin/marrow` on port 7399 with a throwaway data folder, so they never touch your own. Set `MARROW_E2E_PORT` to use another port. The player tests make their own small films with `ffmpeg`, and are skipped if it is not installed.

## The eight CI gates

Every pull request must pass these. The workflow is [.github/workflows/ci.yml](../.github/workflows/ci.yml).

| Gate | What it proves | Where |
| --- | --- | --- |
| 1 | Release titles are parsed correctly, from a fixture file | `internal/release` |
| 2 | GB-per-hour caps and runtime maths | `internal/scoring` |
| 3 | Cardigann, Torznab and Newznab against mock servers | `internal/indexer` |
| 4 | Contract tests for all six download clients and the blackhole | `internal/download` |
| 5 | Hardlinks, atomic moves, sample filtering, quarantine, stall recovery, trash expiry | `internal/importer`, `internal/engine`, `internal/storage` |
| 6 | Remote storage: range reads, uploads, encryption | `internal/storage`, `internal/player` |
| 7 | Sign-in, roles, rate limits, SSRF, proxy address spoofing | `internal/auth`, `internal/netguard`, `internal/secrets`, `internal/api` |
| 8 | Liquid Glass on WebGL2, Reduced Glass, and the CSS fallback with no WebGL2 | `web/e2e` |

## Conventions

- Outbound HTTP goes through `internal/netguard`, never `http.DefaultClient`. Choose `netguard.LAN` for services the user configured on their own network and `netguard.Public` for everything else.
- Secrets are stored with `secrets.Box` and returned to the interface masked. A new secret field must be named so `secrets.IsSecretKey` recognises it.
- API routes are registered with `s.handle(pattern, minimumRole, fn)`, which applies authentication, the role check, the cross-site check and rate limiting. A route registered straight on the mux gets none of those and needs a written reason.
- User-facing text is plain British English. Say what happened and what to do about it.
- Database changes are new numbered files in `internal/db/migrations`; existing ones are never edited. See below.

## Changing the database

The promise to people who run Marrow is in [Updating](updating.md): install the new version, start it, done. These rules keep it.

1. **A released migration is never edited**, renamed, renumbered or removed. People have already run it and never will again, so an edit reaches new installations only. `internal/db/migrations.lock` lists the released ones with their checksums, and a test fails if one differs. Until a migration is in that file it can still be changed.
2. **Add.** New tables, and new columns with a default. Old rows must make sense without anyone touching them.
3. **Removing or renaming takes two releases.** In the first, stop using the column. In a later one, drop it. `testutil.Kept` in the update tests will then need to be told.
4. **Every change is tested with rows.** Put some for each new table or column in `internal/db/testdata/rows`, in a file named after the lowest schema they fit. The tests fail if a released layout has a table with no rows.
5. **Any version can update straight to the newest.** The tests go from every release directly, and release by release.
6. **Nothing by hand, ever.** If a change seems to need the user to do something, it needs a different design.

How an update runs (`internal/db/migrate.go`, `internal/app/update.go`):

- `app.New` first looks at the database without changing it, and refuses to start if a newer Marrow has changed it.
- It takes a snapshot into the backups folder and checks that it can be read.
- All pending migrations run in one transaction, with `PRAGMA foreign_key_check` and `PRAGMA quick_check` before it is committed. A migration must not contain `BEGIN`, `COMMIT`, `PRAGMA` or `VACUUM`. Foreign keys are not enforced while migrations run, so a table can be rebuilt without emptying the ones that refer to it; it also means a `DELETE` does not cascade, and the check will fail if rows are left pointing at nothing.
- On failure the transaction is rolled back. If part of it was kept all the same, the snapshot is put back.

`quick_check` was chosen over `integrity_check` by measuring on 50,000 episodes and as many files: about 0.1 seconds against 0.4. It leaves out only the comparison of indexes with their tables. Measure again with:

```bash
MARROW_MEASURE=1 go test ./internal/db -run Measure -v
```

### Recording a release

```bash
internal/db/release-schema.sh v0.1.8
```

This adds the release's new migrations to `migrations.lock` and writes its layout to `internal/db/testdata/released`, so that updating from it is tested from then on. Run it just before tagging, and commit the result.

### Other things that are stored

The same promise covers everything Marrow writes down.

- **Settings** are JSON in the `settings` table. Fill in the defaults, then read over them, and carry on when that fails. A new field needs a default that suits people who have never seen it. A test starts Marrow with every setting unreadable; add new keys to it.
- **JSON columns** follow the same rule.
- **Sealed secrets** begin with a version (`mrw1:`). A new format needs a new prefix, and `secrets.Box` must go on opening the old one. The master key and the label passed to `Derive` never change.
- **Browser storage** may hold anything: check a value before using it.
- **`desktop.json`** is also written by the Windows installer, which knows only the `tray` field and writes the whole file. Teach the installer about a new field before adding one.
- **Paths** are part of the format too: the data folder on each system, `/config` in the image, `/etc/marrow/marrow.env` and the service name.

## Releasing

See [Releasing](releasing.md). In short: pushing a tag such as `v0.1.3` runs [.github/workflows/release.yml](../.github/workflows/release.yml), which tests, builds for every system and publishes a pre-release. Versions stay at 0.1.x.
