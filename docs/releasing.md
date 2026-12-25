# Releasing

Two rules, and they hold for every release:

1. **Every release is published for every system.** Never for one platform alone.
2. **The version stays at 0.1.x.** Only the last number goes up: 0.1.0, 0.1.1, 0.1.2 and so on. Every release is marked as a pre-release.

Moving to 0.2 or 1.0 is the owner's decision. Do not do it unless asked in so many words, and change this page and the guard in the workflow in the same commit.

## What "every system" means

A release is complete only when it carries all of these.

| System | What is published |
| --- | --- |
| Docker, Intel and ARM | `ghcr.io/usersaynoso/marrow:<version>` and `:latest`, for `linux/amd64` and `linux/arm64` |
| Windows | `Marrow-0.1.x-Windows-64-bit-Setup.exe`, the installer |
| Mac, Apple silicon | `Marrow-0.1.x-macOS-Apple-Silicon.dmg`, a disk image holding `Marrow.app` and `Read Me First.txt` (how to get past the Mac's warning about an unsigned app) |
| Mac, Intel | `Marrow-0.1.x-macOS-Intel.dmg` |
| Linux, Intel or AMD | `Marrow-0.1.x-Linux-Intel-AMD-64-bit.tar.gz` |
| Linux, 64-bit ARM | `Marrow-0.1.x-Linux-ARM-64-bit.tar.gz` |
| Linux, 32-bit ARM | `Marrow-0.1.x-Linux-ARM-32-bit.tar.gz` |
| Debian and Ubuntu | `Marrow-0.1.x-Debian-Ubuntu-Intel-AMD.deb` and `-ARM.deb` |
| Fedora and Red Hat | `Marrow-0.1.x-Fedora-RedHat-Intel-AMD.rpm` and `-ARM.rpm` |
| Alpine | `Marrow-0.1.x-Alpine-Intel-AMD.apk` and `-ARM.apk` |
| Checksums | `Marrow-0.1.x-checksums.txt` |

That is 13 files on the GitHub release, plus the Docker image.

## File names say who they are for

Someone who has never heard of "darwin" or "amd64" must be able to pick their download. So every file is named `Marrow-<version>-<system>-<chip>`, in the words people use: macOS, Windows, Debian-Ubuntu, Apple-Silicon, Intel-AMD, ARM. Never publish a file under a build tool's own name (`darwin-arm64`, `x86_64`, `aarch64`).

The names are made in one place, [deploy/packaging/release-files.sh](../deploy/packaging/release-files.sh). Change them there and in the table above together.

## No leftover build files

Once a release is published, the only copies worth keeping are the 13 files on the release and the image in the registry. Everything else goes:

- **On GitHub.** The Release workflow ends by deleting every Actions artifact and build cache in the repository. Docker build records are not saved at all, and CI keeps its own working files for a day (three for a failed browser test report).
- **In the workflow.** `release-files.sh` removes the per-platform build folders as it packs them, so only the 13 named files are left to upload.
- **On your machine.** A rehearsal fills `dist/`. Delete it when you are done: `rm -rf dist`. Never commit it (git ignores it).

## How a release is made

Pushing a tag named `v0.1.x` is the whole trigger. [.github/workflows/release.yml](../.github/workflows/release.yml) then:

1. Refuses any tag that is not `v0.1.x`.
2. Builds the Mac app for both chips and packs each into a disk image. This part runs on a Mac runner, because the menu bar icon is compiled against macOS and the disk image is made by `hdiutil`.
3. Runs the tests.
4. Builds the Linux and Windows programs, the Windows installer (with NSIS) and the six Linux packages, and collects the two Mac disk images.
5. Names the files by system, and refuses to go on if any of the 13 is missing.
6. Builds and pushes the Docker image for both architectures.
7. Attaches the files to the GitHub release and marks it a pre-release. If the release already exists (with hand-written notes), it is kept and the files are added to it.
8. Deletes the leftover build files (see above).

Nothing is built or uploaded by hand. If a platform fails, fix the cause and release the next patch number; do not publish a partial release.

## The Trakt client ID

Release builds carry the client ID of Marrow's own Trakt app, which is the only one Marrow uses ([trakt.md](trakt.md)). It is the repository secret `TRAKT_CLIENT_ID` (Settings, Secrets and variables, Actions) and is never committed. The Release workflow passes it to the Mac app, the Linux and Windows programs and the Docker image; the Linux packages and the Windows installer are made from those programs. CI does not get it.

The secret must hold the ID of the app that has Production access on Trakt, not of an earlier Development one. The app's redirect URI on Trakt must be exactly `https://usersaynoso.github.io/Marrow/trakt`, which is `redirect` in `internal/trakt/client.go`. If the ID ever changes, everyone who connected with the old one is asked to connect again.

If the secret is missing, the release still builds, but nobody can use Trakt with it. After a release, open Settings, Trakt on an installed copy: **Built-in Trakt app** should say Yes.

The ID is kept out of the workflow logs: GitHub masks it, make and the Mac script never print it, and nothing runs with `set -x`. Do not add that to a step that has the ID. It is not a secret once released, though, and that is accepted. It can be read out of any published program, and because it is a Docker build argument it may also show in the image's build record (provenance) or in `docker history` of the build stage. It names the app and is not a password.

## Steps

1. Make sure `main` is green in CI.
2. Record the database layout, and commit what it writes:

   ```bash
   internal/db/release-schema.sh v0.1.1
   ```

   It adds any new migrations to `internal/db/migrations.lock`, which can never be changed after that, and keeps this release's layout so that updating from it is always tested. Then the update tests must pass:

   ```bash
   go test ./internal/db ./internal/app ./internal/api
   ```

3. Write the release notes: what changed, for someone who runs Marrow at home. Plain British English. Never tell people to do anything to the database or to make a backup first: Marrow does both itself ([Updating](updating.md)).
4. Commit, tag and push. The version file is `web/package.json`; the next patch number is worked out from it and the newest tag.

   With the commit-and-push skill, that is the usual run plus `--manifest web/package.json`. It bumps the version, tags `v0.1.x`, pushes and creates the pre-release with your notes.

   By hand, it is: set `"version"` in `web/package.json`, commit, then

   ```bash
   git tag v0.1.1
   ```

   ```bash
   git push origin main v0.1.1
   ```

5. Wait for the Release workflow (about 15 minutes).
6. Check the result, every time:

   ```bash
   gh release view v0.1.1 --repo usersaynoso/Marrow --json isPrerelease,assets --jq '{pre: .isPrerelease, files: (.assets | length)}'
   ```

   It must say `"pre": true` and `"files": 13`. Then check the image has both architectures:

   ```bash
   docker buildx imagetools inspect ghcr.io/usersaynoso/marrow:0.1.1
   ```

   Last, check that anyone can pull the image without signing in. This asks for it as a stranger would:

   ```bash
   curl -fsS -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $(curl -fsS 'https://ghcr.io/token?scope=repository:usersaynoso/marrow:pull' | sed 's/.*"token":"\([^"]*\)".*/\1/')" -H 'Accept: application/vnd.oci.image.index.v1+json' https://ghcr.io/v2/usersaynoso/marrow/manifests/0.1.1
   ```

   It must say `200`. If it fails, the package is private and `docker pull` is refused for everyone, as it was until 0.1.7. The owner can change that on GitHub: open the `marrow` package, then Package settings, Change visibility, Public. Then check again.

A release is not finished until all three checks pass.

## Installed programs, not loose binaries

The Windows and Mac downloads are programs people install: an installer and an app in a disk image, each with an icon, a start-at-sign-in switch and an optional icon by the clock or in the menu bar. The Linux packages and archives add an applications menu entry. [Installing](install.md) describes what people get.

Neither the Windows installer nor the Mac app is signed with a paid certificate, so Windows SmartScreen and macOS Gatekeeper warn the first time. The README tells people how to get past that. Signing needs the owner's own Apple Developer ID and Windows code-signing certificate; do not add either without being asked.

The icons all come from the logo, `web/src/assets/marrow-logo.webp`, through [deploy/packaging/icons/make-icons.py](../deploy/packaging/icons/make-icons.py). Rerun it if the logo changes.

## Rehearsing locally

The packaging can be run without publishing anything:

```bash
make web && make dist VERSION=v0.1.1 PLATFORMS="linux/amd64 linux/arm64 linux/arm windows/amd64"
```

```bash
make installer VERSION=v0.1.1
```

```bash
make package VERSION=v0.1.1 ARCH=amd64 && make package VERSION=v0.1.1 ARCH=arm64
```

On a Mac, also build the two disk images:

```bash
make mac-app VERSION=v0.1.1
```

```bash
deploy/packaging/release-files.sh v0.1.1
```

This needs [nfpm](https://nfpm.goreleaser.com) and [NSIS](https://nsis.sourceforge.io) (`makensis`) on your PATH. Anywhere but a Mac there are no disk images, so put `SKIP_MAC=1` in front of the last command; it then expects 11 files instead of 13. The files land in `dist/`, which git ignores. Delete `dist/` afterwards.

## The README screenshots

The pictures in [docs/screenshots](screenshots) are taken from a throwaway copy of Marrow holding a demo library, at 1400 by 880, once in light mode and once in dark. Retake them when a screen changes noticeably. Never take them from a real library: they are public.
