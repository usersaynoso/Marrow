# Watching a download before it has finished

A player can read a film or episode from Marrow while qBittorrent or NZBGet is still downloading it. Marrow already knows the download client, the job and where its files are, so the player only needs the queue item's id and a Marrow API key.

Marrow's own web player does this with a **Watch now** button. The first part of this page is about that, and which downloads can be watched. The rest is the reference for anyone writing another player.

## In Marrow

**Watch now** is on each download under Activity, Queue, and on a title's page while something is downloading for it: beside the title, beside each download, and beside each episode (not on a phone, where the rows are too narrow). It needs the editor or admin role, like the queue itself.

It opens a page that asks the download client for the start of the video first, shows how much has arrived, and plays as soon as it can. If the download holds several episodes, you choose one and Marrow asks for that one first. If no file name matches that episode, Marrow says so and lets you pick the file. It never plays a different one in its place. A paused download is resumed.

- **If you catch up with the download, the video waits** and then carries on by itself. If it is arriving more slowly than it plays, the page says so, and about how long to leave it to watch without pauses.
- **You can skip as far as the download has got.** The page shows how far that is.
- **When it finishes and is imported, it keeps playing.** A button opens the copy in your library at the same place. An imported download opened afresh goes straight to the library player.
- **Your place is kept,** when Marrow knows which film or episode it is. You can carry on later, here or from your library. The keys, speed, volume and full screen work as they do in the library player.
- **If the download is cancelled,** playback stops and says why.

Nothing is re-encoded. Almost everything is repackaged for the browser by ffmpeg as it arrives, which works for an MKV and needs only the start of the file. This keeps a second copy of what has arrived in Marrow's cache folder until a few minutes after you stop watching (45 minutes once all of it is repackaged). If that would leave the disk with too little room (a twentieth of it, at least 2 GiB and at most 10), Marrow does not start, or stops and clears the copy away, and the page says so. Marrow cannot read free space on Windows, so it does not check there. An MP4 with its index at the end is played as it is, because its index has been fetched already.

Some things it cannot do:

- **It plays only what your browser can decode.** Many browsers cannot play HEVC, Dolby Digital or DTS. The page says which part is the trouble. Once the download is in your library, the player there offers your media servers instead.
- **It needs ffmpeg,** which the Docker image includes. Without it only an MP4 or WebM can be tried, and it may not start until the whole file has arrived.
- **Subtitles** are not shown until the file is in the library.

## What works

| Download client | Before it has finished | Once it has finished |
| --- | --- | --- |
| qBittorrent | Yes | Yes |
| NZBGet | Yes, see below | Yes |
| Transmission, Deluge, rTorrent, SABnzbd, a watch folder | No | Yes |

"Once it has finished" covers a download waiting to be imported and one already in the library, so a player can use the same three addresses for anything in the queue. Imported items stay in the queue for a day.

On **Windows** nothing can be watched before it has finished. Windows will not let a file be moved while another program has it open, and the import has to win.

### NZBGet

How much can be watched depends on how the release was posted:

- **In RAR volumes, with DirectUnpack on.** The video can be watched as it is unpacked. If the volumes store the video without compressing it (most do, and they must be RAR5), Marrow also serves the end of the file straight from the last volume, which an MP4 needs before it can start.
- **Not in RAR, with DirectWrite on.** NZBGet writes the video in place, in no particular order, and Marrow asks the filesystem which parts have been written. This needs Linux, macOS or FreeBSD and a filesystem that keeps track of unwritten parts and has blocks of 128 KiB or smaller: ext4, XFS, Btrfs and ZFS at its default record size all do. If Marrow cannot be sure which parts are written, it says so and waits for the download to finish. It never guesses.
- **Anything else** (DirectUnpack or DirectWrite switched off, compressed or encrypted archives) can be watched once it has finished.

### Marrow has to be able to read unfinished downloads

Many people share only their *finished* downloads folder with Marrow. That is enough for importing, but not for this. Marrow needs to see the folder the client downloads into:

- qBittorrent: the save folder, and "Keep incomplete torrents in" if you use it.
- NZBGet: `InterDir` if it is set, otherwise `DestDir`.

With Docker, mount that folder into Marrow's container. If Marrow sees it under a different path from the client, add a path mapping under Settings, Download clients. When the folder cannot be seen, the status says so and names it, and Settings, Health carries a note. Everything else carries on working.

## The three addresses

`{id}` is the `id` of an item from `GET /api/v1/queue`. All three need the same access as the queue itself: a signed-in editor or admin, or an API key with the Admin scope, sent as `X-Api-Key`.

| Address | Does |
| --- | --- |
| `POST /api/v1/queue/{id}/watch` | Asks the download client to fetch the video in playing order, then answers with the status. Safe to call again and again. |
| `GET /api/v1/queue/{id}/watch` | The status. |
| `GET /api/v1/queue/{id}/watch/stream` | The video's bytes, by `Range`. |

All three take optional `season` and `episode` numbers, to choose a file in a season pack. Give both or neither. With neither, a queue item for exactly one episode uses that episode; otherwise the biggest video is chosen, leaving out samples and trailers.

When an episode is asked for in a pack and no file name matches it, nothing is chosen: `ready` stays `false`, `unsure` is `true` and `files` lists the names. `POST /api/v1/queue/{id}/watch/choose` (with the same `season` and `episode`) and `{"file": "name"}` settles it, for every player, until Marrow restarts. A download for a single episode still uses its biggest video, unless there are several and that one is plainly another episode.

Preparing does this:

- **qBittorrent:** switches on sequential download and first-and-last-piece priority (only if they are off), and gives the chosen file the highest priority.
- **NZBGet:** moves the job to the top of the queue, and its last RAR volume to the top of its files.
- If the download is paused, it is resumed, and Marrow's queue shows it as running again.

### Status

```json
{
  "ready": true,
  "streamable": true,
  "name": "Film.2024.1080p.mkv",
  "size": 8123456789,
  "sizeKnown": true,
  "complete": false,
  "growing": false,
  "tailFirst": true,
  "contiguous": 52428800,
  "downloaded": 73400320,
  "progress": 0.009,
  "state": "downloading",
  "reason": "",
  "ranges": []
}
```

| Field | Meaning |
| --- | --- |
| `ready` | The file is open, its start is here, and it is not an MP4 still waiting for its index. |
| `streamable` | `false` when it can only be watched once it has finished. `reason` says why. |
| `name` | The video's file name. |
| `size`, `sizeKnown` | Its size in bytes. An estimate until `sizeKnown` is `true`. |
| `complete` | The whole file is here. |
| `growing` | NZBGet: the file fills from the start. `false` for torrents. |
| `tailFirst` | `true` for torrents, where the end is fetched early. |
| `contiguous` | Bytes available from the start without a gap. |
| `downloaded` | Bytes available in all. |
| `progress` | 0 to 1. |
| `state` | The download client's own word for the download's state. |
| `reason` | A plain sentence when it cannot be watched yet, otherwise empty. |
| `unsure` | Only when `true`: no file is plainly the episode asked for. |
| `files` | The video names to choose from when `unsure`, and after one was chosen. Otherwise left out. |
| `ranges` | Available `[start, end)` pairs, at most 64, only while `growing`. Always a list, never `null`. |

### Stream

Send `Range: bytes=start-` or `bytes=start-end`. One range only. Without the header, the read starts at 0.

| Answer | Meaning |
| --- | --- |
| `206` | Bytes from `start`. **The answer may be shorter than you asked for**: it stops at the first byte that has not arrived, and is never more than 8 MiB. Read `Content-Range` and ask again from where it ended. |
| `503` with `Retry-After: 1` | The first byte is not here yet. Marrow waited up to 15 seconds for it. Ask again. The body is the status. |
| `416` | `start` is past the end of a complete file. The body is the status. |
| `404` | The download is no longer in the queue, or its download client no longer has it and it never finished. A cancelled download is never served as if it were whole. |
| `400` | The `Range` header was not understood. |
| `429` | Too many requests. Marrow allows about 20 a second from one address, so read in blocks of 1 MiB or more. |

`Content-Range` ends in `/*` until the size is known.

Every `206`, `503` and `416` carries these headers, so a player can keep itself up to date without asking for the status:

| Header | Value |
| --- | --- |
| `X-Marrow-Watch-Size` | As `size`. |
| `X-Marrow-Watch-Size-Known` | `1` or `0`. |
| `X-Marrow-Watch-Complete` | `1` or `0`. |
| `X-Marrow-Watch-Growing` | `1` or `0`. |
| `X-Marrow-Watch-Contiguous` | As `contiguous`. |
| `X-Marrow-Watch-Ranges` | As `ranges`, written `start-end,start-end`. Empty unless `growing`. |

Marrow only ever sends bytes that have been downloaded. The bytes are the original file's: nothing is re-encoded or repackaged.

### Through the import

Marrow keeps the file open while it is being read, so playback carries on when the download finishes and the file is moved into the library. A file nobody has read for 15 minutes is closed. After that, or after Marrow restarts, an imported item is served from the library, on whatever storage that is.
