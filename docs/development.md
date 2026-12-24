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

That builds the web app into `web/dist` and then both binaries into `bin/`. `make build` rebuilds just the binaries. A build has no Trakt app of its own unless `TRAKT_CLIENT_ID` is set in the environment; add one under Settings, Trakt instead.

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
- Database changes are new numbered files in `internal/db/migrations`; existing ones are never edited.

## Releasing

See [Releasing](releasing.md). In short: pushing a tag such as `v0.1.3` runs [.github/workflows/release.yml](../.github/workflows/release.yml), which tests, builds for every system and publishes a pre-release. Versions stay at 0.1.x.
