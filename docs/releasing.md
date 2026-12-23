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
| Windows | `marrow-v0.1.x-windows-amd64.zip` |
| Mac, Apple silicon | `marrow-v0.1.x-darwin-arm64.tar.gz` |
| Mac, Intel | `marrow-v0.1.x-darwin-amd64.tar.gz` |
| Linux, Intel | `marrow-v0.1.x-linux-amd64.tar.gz` |
| Linux, 64-bit ARM | `marrow-v0.1.x-linux-arm64.tar.gz` |
| Linux, 32-bit ARM | `marrow-v0.1.x-linux-arm.tar.gz` |
| Debian and Ubuntu | two `.deb` packages (amd64, arm64) |
| Fedora and Red Hat | two `.rpm` packages (x86_64, aarch64) |
| Alpine | two `.apk` packages (x86_64, aarch64) |
| Checksums | `SHA256SUMS` |

That is 13 files on the GitHub release, plus the Docker image.

## How a release is made

Pushing a tag named `v0.1.x` is the whole trigger. [.github/workflows/release.yml](../.github/workflows/release.yml) then:

1. Refuses any tag that is not `v0.1.x`.
2. Runs the tests.
3. Builds the binaries for all six platforms and the six Linux packages.
4. Refuses to go on if any of the 13 files is missing.
5. Builds and pushes the Docker image for both architectures.
6. Attaches the files to the GitHub release and marks it a pre-release. If the release already exists (with hand-written notes), it is kept and the files are added to it.

Nothing is built or uploaded by hand. If a platform fails, fix the cause and release the next patch number; do not publish a partial release.

## Steps

1. Make sure `main` is green in CI.
2. Write the release notes: what changed, for someone who runs Marrow at home. Plain British English.
3. Commit, tag and push. The version file is `web/package.json`; the next patch number is worked out from it and the newest tag.

   With the commit-and-push skill, that is the usual run plus `--manifest web/package.json`. It bumps the version, tags `v0.1.x`, pushes and creates the pre-release with your notes.

   By hand, it is: set `"version"` in `web/package.json`, commit, then

   ```bash
   git tag v0.1.1
   ```

   ```bash
   git push origin main v0.1.1
   ```

4. Wait for the Release workflow (about 15 minutes).
5. Check the result, every time:

   ```bash
   gh release view v0.1.1 --repo usersaynoso/Marrow --json isPrerelease,assets --jq '{pre: .isPrerelease, files: (.assets | length)}'
   ```

   It must say `"pre": true` and `"files": 13`. Then check the image has both architectures:

   ```bash
   docker buildx imagetools inspect ghcr.io/usersaynoso/marrow:0.1.1
   ```

A release is not finished until both checks pass.

## Rehearsing locally

The packaging can be run without publishing anything:

```bash
make web && make dist VERSION=v0.1.1
```

```bash
make package VERSION=v0.1.1 ARCH=amd64 && make package VERSION=v0.1.1 ARCH=arm64
```

This needs [nfpm](https://nfpm.goreleaser.com) on your PATH. The results land in `dist/`, which git ignores.

## The README screenshots

The pictures in [docs/screenshots](screenshots) are taken from a throwaway copy of Marrow holding a demo library, at 1400 by 880, once in light mode and once in dark. Retake them when a screen changes noticeably. Never take them from a real library: they are public.
