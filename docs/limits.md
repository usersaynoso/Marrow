# Known limits in version 0.1

Decisions taken for version 0.1, and things that are not done yet.

## By design

- **SQLite only.** The database layer is kept behind an adapter, but PostgreSQL is not supported in 0.1.0.
- **No re-encoding.** The player plays files the browser can decode, and repackages others (for example MKV to HLS) without touching the video. A file whose video or audio codec the browser cannot play is handed to Plex, Jellyfin or Emby with a direct link.
- **Your own metadata keys.** Marrow uses your TMDB key, and optionally a TVDB key. There is no shared key or proxy service.
- **Four kinds of storage:** this server's disks, S3-compatible services, SFTP and WebDAV. Google Drive and others are planned for a later version.
- **Films and series only.** Music is not in 0.1. The database has placeholders for it, and nothing shows in the interface.

## Not done

- **Archives are not unpacked.** A download that arrives as RAR or ZIP files is quarantined for you to deal with. Most download clients can unpack for you.
- **Seeking in repackaged playback** only reaches as far as ffmpeg has got. Direct playback seeks freely.
- **A file holding several episodes** is recorded once per episode, pointing at the same file.
- **File names on encrypted remote storage are not encrypted,** only file contents.
- **Changing a title's library folder does not move its existing files.** New downloads go to the new folder.
- **Restoring a backup is a command-line job,** not a button.
- **The compatibility addresses** for Radarr, Sonarr and Overseerr cover a common subset of those APIs.

## Tested against stand-ins, not the real thing

The automated tests exercise each integration against a mock that behaves as its documentation says. These have **not** been run against a live service for v1.0, so expect teething troubles and please report them:

- Storage: Amazon S3, Backblaze B2, Cloudflare R2, Wasabi and real SFTP and WebDAV servers (the tests use in-process servers).
- Media servers: Plex, Jellyfin, Emby.
- Download clients: qBittorrent, Transmission, Deluge, rTorrent, SABnzbd, NZBGet.
- Indexers: live Torznab and Newznab servers, real Cardigann definitions, FlareSolverr.
- Notifications: Discord, Telegram, Slack, Pushover, ntfy, Gotify.
- Subtitles: OpenSubtitles.
- Cloudflare Tunnel against Cloudflare itself (the tests use a stand-in for cloudflared).
- Sign-in with a real OpenID Connect provider.
- Importing from a live Radarr or Sonarr.

## Platforms

- Linux and macOS are the supported platforms. The Linux packages and the Docker image are built by the release workflow; the image has not been built or run on the development machine.
- The Windows build compiles but has not been run.
