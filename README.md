# Marrow

A media control plane for the homelab, in one binary. Marrow finds films and series, sends them to your download client, files them in your library, plays them in the browser and keeps Plex, Jellyfin or Emby in step. It also gives you a home page for the rest of your services.

It does the jobs usually split between Radarr, Sonarr, a request portal and a dashboard, with one sign-in and one set of settings.

## What it does

- **Library.** Films and series with monitoring, quality presets, a calendar (with an iCal feed), a wanted list and a mass editor.
- **Presets first.** Pick "1080p - Smallest File" or "4K - Best Quality" and get on with your day. Size caps are set in GB per hour, so a three-hour film and a twenty-minute episode are judged fairly.
- **Indexers.** Ready-made public indexers (The Pirate Bay, YTS, LimeTorrents, Torrents-CSV) added with one click, plus Torznab, Newznab and Cardigann definitions, with rate limits, back-off and an optional FlareSolverr address.
- **Download clients.** qBittorrent, Transmission, Deluge, rTorrent, SABnzbd, NZBGet and a blackhole folder. Stalled and bad downloads are blocklisted and replaced.
- **Import.** Hardlinks for torrents, atomic moves for Usenet, samples and fakes filtered out, anything doubtful quarantined for you to decide. Deleted and replaced files go to a trash with a time limit.
- **Storage.** This server's disks, S3-compatible buckets (Amazon S3, Backblaze B2, Cloudflare R2, Wasabi, MinIO), SFTP and WebDAV, with optional encryption for remote files.
- **Playback.** A built-in player. Files the browser can decode play directly; others are repackaged on the fly without re-encoding; anything else is handed to your media server with a direct link.
- **Requests.** People ask for titles; quotas and approval keep it sensible.
- **Subtitles.** Fetched to match the release, in the languages you choose.
- **Home page.** Tiles for your other services with health badges, and embedded tabs.
- **Users.** Passwords (Argon2id), two-factor codes, OpenID Connect, reverse-proxy header sign-in and optional trust for your home network. Four roles: viewer, requester, editor and admin.
- **Remote access.** A supervised Cloudflare Tunnel, so nothing needs opening on your router.
- **Operations.** Notifications (Discord, Telegram, Slack, Pushover, ntfy, Gotify, webhooks), scheduled backups, health checks and a support bundle with secrets removed.
- **Moving in.** Imports from Radarr and Sonarr, or from folders already on disk, without moving a file. Tools written for Radarr, Sonarr or Overseerr can talk to Marrow instead.

## Quick start

### Docker

```bash
docker run -d --name marrow -p 7373:7373 -v ./config:/config -v /path/to/data:/data ghcr.io/usersaynoso/marrow:latest
```

Or use [deploy/docker-compose.yml](deploy/docker-compose.yml). The image includes ffmpeg and cloudflared.

Open `http://localhost:7373` on the same machine and follow the wizard. To run the wizard from another computer, set `MARROW_SETUP_TOKEN` first: see [Installing](docs/install.md).

### A binary

Download the archive for your system from the releases page, then:

```bash
./marrow
```

Marrow keeps everything in `./data` unless `MARROW_DATA_DIR` says otherwise. Install ffmpeg for playback of files the browser cannot read directly, and for subtitle extraction.

### Linux packages

The `.deb`, `.rpm` and `.apk` packages install a `marrow` service that starts on boot and keeps its data in `/var/lib/marrow`.

## Documentation

- [Installing](docs/install.md): Docker, packages, systemd, macOS, reverse proxies.
- [Configuration](docs/configuration.md): environment variables, the data folder, the command line.
- [Security](docs/security.md): how sign-in, secrets, remote access and outbound requests are handled.
- [Moving from Radarr and Sonarr](docs/migrating.md): importers, folder scans and the compatibility addresses.
- [Backups and restoring](docs/backups.md).
- [Development](docs/development.md): building, testing and the eight CI gates.
- [Known limits](docs/limits.md): what v1.0 does not do.

## Building from source

Needs Go 1.27 and Node 24.

```bash
make all
```

```bash
./bin/marrow
```

## Metadata

Marrow looks titles up with your own TMDB API key, and optionally a TVDB key. Both are free for personal use. This product uses the TMDB API but is not endorsed or certified by TMDB.
