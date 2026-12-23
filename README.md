<p align="center">
  <img src="web/src/assets/marrow-mark.png" alt="" width="96">
</p>

<h1 align="center">Marrow</h1>

<p align="center">
  Your films and series, found, downloaded, filed and played by one small program.
</p>

![The Films page, with a poster for each film and a label saying whether it is available or wanted](docs/screenshots/films-light.jpg)

Marrow runs on a home server, a NAS or an old laptop. You tell it what you want to watch. It finds a good copy, hands it to your download client, files it tidily in your library and keeps Plex, Jellyfin or Emby up to date.

It does the jobs usually split between Radarr, Sonarr, a request portal and a dashboard, with one sign-in and one set of settings.

> **Early release.** Marrow is at version 0.1 and is a pre-release. It works, but it has had little use outside its author's house. See [Known limits](docs/limits.md).

## Contents

- [A quick tour](#a-quick-tour)
- [Install it](#install-it)
- [First run](#first-run)
- [What it does](#what-it-does)
- [Documentation](#documentation)

## A quick tour

Every screen comes in light and dark. Marrow follows your system setting unless you choose one.

### Your library

Each poster says where the title stands: available, wanted, downloading or unmonitored.

| Light | Dark |
| --- | --- |
| ![Films in light mode](docs/screenshots/films-light.jpg) | ![Films in dark mode](docs/screenshots/films-dark.jpg) |
| ![Series in light mode](docs/screenshots/series-light.jpg) | ![Series in dark mode](docs/screenshots/series-dark.jpg) |

### One film, one page

Search for it, pick a release by hand, change its quality preset, or stop watching for it.

| Light | Dark |
| --- | --- |
| ![A film's page in light mode](docs/screenshots/film-light.jpg) | ![A film's page in dark mode](docs/screenshots/film-dark.jpg) |

### Search from anywhere

Type in the side menu. Titles you already have come first; anything else can be added with one click.

| Light | Dark |
| --- | --- |
| ![Searching for a title in light mode](docs/screenshots/search-light.jpg) | ![Searching for a title in dark mode](docs/screenshots/search-dark.jpg) |

### Discover

Browse what is popular and new, and add what takes your fancy.

| Light | Dark |
| --- | --- |
| ![Discover in light mode](docs/screenshots/discover-light.jpg) | ![Discover in dark mode](docs/screenshots/discover-dark.jpg) |

### Home

A start page for the whole server: recent additions, plus tiles for your other services with a health badge on each.

| Light | Dark |
| --- | --- |
| ![Home in light mode](docs/screenshots/home-light.jpg) | ![Home in dark mode](docs/screenshots/home-dark.jpg) |

### Calendar and wanted list

See what is coming out, and what Marrow is still looking for.

| Calendar | Wanted |
| --- | --- |
| ![The calendar in light mode](docs/screenshots/calendar-light.jpg) | ![The wanted list in light mode](docs/screenshots/wanted-light.jpg) |
| ![The calendar in dark mode](docs/screenshots/calendar-dark.jpg) | ![The wanted list in dark mode](docs/screenshots/wanted-dark.jpg) |

### Quality presets

Pick "1080p - Smallest File" or "2160p - Best Quality" and get on with your day. No custom formats to learn.

| Light | Dark |
| --- | --- |
| ![Quality presets in light mode](docs/screenshots/presets-light.jpg) | ![Quality presets in dark mode](docs/screenshots/presets-dark.jpg) |

### Indexers

Four public indexers are built in and added with one click. Torznab, Newznab and Cardigann definitions work too.

| Light | Dark |
| --- | --- |
| ![Indexers in light mode](docs/screenshots/indexers-light.jpg) | ![Indexers in dark mode](docs/screenshots/indexers-dark.jpg) |

### Sign in

| Light | Dark |
| --- | --- |
| ![Sign in, light mode](docs/screenshots/login-light.jpg) | ![Sign in, dark mode](docs/screenshots/login-dark.jpg) |

## Install it

Every release is published for all of these at once. Pick the one that matches your machine on the [releases page](https://github.com/usersaynoso/Marrow/releases).

| Your system | What to download |
| --- | --- |
| Docker (any system, Intel or ARM) | Nothing: use the image `ghcr.io/usersaynoso/marrow` |
| Windows | `Marrow-…-Windows-64-bit.zip` |
| Mac, Apple silicon (M1 and later) | `Marrow-…-macOS-Apple-Silicon.tar.gz` |
| Mac, Intel | `Marrow-…-macOS-Intel.tar.gz` |
| Linux, Debian or Ubuntu | `Marrow-…-Debian-Ubuntu-Intel-AMD.deb` |
| Linux, Fedora or Red Hat | `Marrow-…-Fedora-RedHat-Intel-AMD.rpm` |
| Linux, Alpine | `Marrow-…-Alpine-Intel-AMD.apk` |
| Linux, anything else | `Marrow-…-Linux-Intel-AMD-64-bit.tar.gz` |
| Raspberry Pi and other ARM machines | the file with `ARM` where the others say `Intel-AMD`: `Linux-ARM-64-bit`, or `Linux-ARM-32-bit` for an older Pi |

Not sure whether a Mac is Apple silicon or Intel? Open the Apple menu and choose About This Mac. "Chip: Apple M…" means Apple silicon; "Processor: Intel" means Intel.

### Docker

```bash
docker run -d --name marrow -p 7373:7373 -v ./config:/config -v /path/to/media:/data ghcr.io/usersaynoso/marrow:latest
```

Or use [deploy/docker-compose.yml](deploy/docker-compose.yml). The image already contains ffmpeg and cloudflared.

### Windows

1. Unzip the download.
2. Double-click `marrow.exe`.
3. Leave its window open: closing it stops Marrow.

The Windows build has not been tested on a Windows machine yet. Treat it as experimental.

### Mac and Linux archives

Unpack the archive, then run this in the unpacked folder:

```bash
./marrow
```

On a Mac the download is not signed by Apple, so macOS may refuse to open it. If it does, run this once in the unpacked folder and try again:

```bash
xattr -d com.apple.quarantine marrow marrowctl
```

### Linux packages

The `.deb`, `.rpm` and `.apk` packages install a `marrow` service that starts on boot and keeps its data in `/var/lib/marrow`.

More detail, including reverse proxies and running as a service on a Mac, is in [Installing](docs/install.md).

## First run

1. Open `http://localhost:7373` on the machine Marrow runs on.
2. Follow the wizard: it creates your admin account and asks where your films and series live.
3. Paste in a free [TMDB API key](https://www.themoviedb.org/settings/api), which Marrow uses to look titles up.
4. Add a download client under Settings, Download clients.
5. Add an indexer under Settings, Indexers. The ready-made ones take one click.

Then add a film and watch it arrive.

Setting up from a different computer? Set `MARROW_SETUP_TOKEN` first: see [Installing](docs/install.md).

Marrow keeps everything in `./data` unless `MARROW_DATA_DIR` says otherwise. Install ffmpeg if you want to play files your browser cannot read directly, or to pull subtitles out of files.

## What it does

**Finding and downloading**

- **Indexers.** The Pirate Bay, YTS, LimeTorrents and Torrents-CSV ready-made, plus Torznab, Newznab and Cardigann definitions.
- **Download clients.** qBittorrent, Transmission, Deluge, rTorrent, SABnzbd, NZBGet and a blackhole folder.
- **Sensible choices.** Releases are scored on quality, size, seeders and age. A torrent with one seeder, or an old Usenet post, is marked down.
- **Recovery.** Stalled and bad downloads are blocklisted and replaced.

**Your library**

- **Films and series** with a calendar (and an iCal feed), a wanted list and a mass editor.
- **Tidy imports.** Hardlinks for torrents, moves for Usenet, samples and fakes filtered out, anything doubtful set aside for you to decide.
- **Storage.** This server's disks, S3-compatible buckets, SFTP and WebDAV.
- **Subtitles** fetched to match the release, in the languages you choose.
- **Media servers.** Plex, Jellyfin and Emby are told when something arrives.

**Watching and sharing**

- **A built-in player** for anything your browser can play, with a direct link to your media server for the rest.
- **Requests.** Family and friends ask for titles; quotas and approval keep it sensible.
- **Users.** Passwords, two-factor codes, OpenID Connect and four roles, from viewer to admin.
- **Remote access** through a Cloudflare Tunnel, so nothing needs opening on your router.

**Looking after itself**

- **Backups** on a schedule, health checks, and notifications to Discord, Telegram, Slack, ntfy and others.
- **Moving in.** Imports from Radarr and Sonarr, or from folders already on disk, without moving a file.

## Documentation

- [Installing](docs/install.md): Docker, packages, systemd, macOS, reverse proxies.
- [Configuration](docs/configuration.md): environment variables, the data folder, the command line.
- [Security](docs/security.md): how sign-in, secrets, remote access and outbound requests are handled.
- [Moving from Radarr and Sonarr](docs/migrating.md): importers, folder scans and the compatibility addresses.
- [Backups and restoring](docs/backups.md).
- [Known limits](docs/limits.md): what this version does not do.
- [Development](docs/development.md): building, testing and the eight CI gates.
- [Releasing](docs/releasing.md): how a new version is published for every system.

## Building from source

Needs Go 1.27 and Node 24.

```bash
make all
```

```bash
./bin/marrow
```

## Metadata

Marrow looks titles up with your own TMDB API key, and optionally a TVDB key. Both are free for personal use. This product uses the TMDB API but is not endorsed or certified by TMDB. The posters in the screenshots come from TMDB.
