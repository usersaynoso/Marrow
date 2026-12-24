# Known limits in version 0.1

Decisions taken for version 0.1, and things that are not done yet.

## By design

- **SQLite only.** The database layer is kept behind an adapter, but PostgreSQL is not supported in 0.1.0.
- **No re-encoding.** The player plays files the browser can decode, and repackages others (for example MKV to HLS) without touching the video. A file whose video or audio codec the browser cannot play is handed to Plex, Jellyfin or Emby with a direct link.
- **Your own metadata keys.** Marrow uses your TMDB key, and optionally a TVDB key. There is no shared key or proxy service.
- **Four kinds of storage:** this server's disks, S3-compatible services, SFTP and WebDAV. Google Drive and others are planned for a later version.
- **Films and series only.** Music is not in 0.1. The database has placeholders for it, and nothing shows in the interface.

## Not done

- **Trakt** covers what has been watched and nothing else: not ratings, watchlists, collections or what is playing now ([trakt.md](trakt.md)).
- **Archives are not unpacked.** A download that arrives as RAR or ZIP files is quarantined for you to deal with. Most download clients can unpack for you.
- **Seeking in repackaged playback** by dragging the bar only reaches as far as ffmpeg has got. The number keys go further: Marrow then repackages from there. Direct playback seeks freely.
- **A file holding several episodes** is recorded once per episode, pointing at the same file.
- **File names on encrypted remote storage are not encrypted,** only file contents.
- **Changing a title's library folder does not move its existing files.** New downloads go to the new folder.
- **Restoring a backup is a command-line job,** not a button.
- **The compatibility addresses** for Radarr, Sonarr and Overseerr cover a common subset of those APIs.
- **Watching a download before it has finished** works with qBittorrent and NZBGet only. Downloads from Transmission, Deluge, rTorrent, SABnzbd and a watch folder can be watched once they have finished. Marrow's own web player does it with the Watch now button, and other players can through an API ([watching.md](watching.md)).
- **The web player and unfinished downloads.** You can skip only as far as the download has got, and there are no subtitles until the file is in the library. Repackaging for the browser needs ffmpeg, and keeps a second copy of what has arrived in the cache folder while you watch.
- **With NZBGet,** it needs DirectUnpack (for releases in RAR volumes) or DirectWrite (for the rest). The end of a file is served early only from RAR5 volumes that store the video uncompressed. A release written in place needs a filesystem that records which parts of a file are unwritten, with blocks of 128 KiB or smaller; where Marrow cannot be sure, it waits for the download to finish.
- **Marrow must be able to read the download client's folder for unfinished downloads** to do any of this. If it cannot, the status and Settings, Health say so.
- **Not on Windows.** There a download can only be watched once it has finished, because an open file cannot be moved and the import has to win.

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
- Watching a download before it has finished, against a live qBittorrent or NZBGet.
- Trakt: signing in with a code, renewing the connection, and reading and changing a real history.

## Platforms

- Linux and macOS are the supported platforms. The Linux packages and the Docker image are built by the release workflow; the image has not been built or run on the development machine.
- The Windows build compiles but has not been run.
