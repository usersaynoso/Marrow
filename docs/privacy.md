# Privacy

Marrow is a program you run on your own computer or server. There is no Marrow account and no Marrow service in the middle: the people who make Marrow never receive your library, what you watch, your settings or your passwords. Everything Marrow knows stays in its data folder on your machine.

This page says what leaves your machine, and when.

## What Marrow never does

- It sends no usage statistics, crash reports or analytics to anyone.
- It shows no adverts and sells nothing.
- It does not send file names or folder paths to any outside service.

## What Marrow contacts, and why

Marrow only talks to outside services to do a job you have set it up for. Each one sees your server's internet address, as any website does, plus what is listed here.

| Service | When | What it is sent |
| --- | --- | --- |
| GitHub | Looking for a newer Marrow, about twice a day. | Nothing about you: a plain request for the list of releases. |
| TMDB, TVDB | Searching for, adding and refreshing films and series, and showing posters. | The titles you search for and the ID numbers of titles in your library. |
| Your indexers and download programs | Searching for and fetching releases. | The searches Marrow runs, to the indexers you added. |
| OpenSubtitles | Only if you set up subtitles. | The titles subtitles are wanted for. |
| Notification services (Discord, Slack, Telegram, Pushover, ntfy and others) | Only if you add one. | The messages you asked for, such as "Download finished". |
| Your media server (Plex, Jellyfin, Emby) | Only if you add one. | Requests to refresh its library. |
| Import lists | Only if you add one. | A request for the list you chose. |
| Remote storage | Only if you add storage that is not on your machine. | Your files, to the storage you chose. |
| Cloudflare Tunnel | Only if you turn on remote access through it. | Traffic between you and your Marrow passes through Cloudflare. |
| Your sign-in provider (OpenID Connect) | Only if you set one up. | The sign-in itself. |
| Trakt | Only for people who connect their own Trakt account. | See below. |

## Trakt

Trakt is off for each person until they connect their own Trakt account under Settings, Account. Nothing is sent for anyone who has not connected.

Once you connect, Marrow sends Trakt:

- the films and episodes you have marked as watched in Marrow, by their TMDB, TVDB or IMDb numbers, and when you watched them;
- the ones you unmark;
- Marrow's version number.

Marrow reads your watched history from Trakt and your Trakt user name. It does not send file names, your Marrow user name, ratings, lists, or anything about titles you have not watched. You choose the direction before the first sync, and **From Trakt only** never changes anything on Trakt.

The keys to your Trakt connection are kept encrypted in Marrow's data folder on your machine. They never reach the people who make Marrow. Disconnecting under Settings, Account removes them from Marrow; it does not delete anything on Trakt. You can also withdraw Marrow's access at any time on Trakt's own site, under your connected apps.

What Trakt does with your history is covered by [Trakt's own privacy policy](https://trakt.tv/privacy). Marrow is not endorsed or certified by Trakt.

More detail: [Trakt](trakt.md).

## Your data and other people in your household

Whoever runs a copy of Marrow is in charge of it. If you share your Marrow with other people, their user names, what they have watched and their Trakt connections are stored on your machine and are in its backups. Each person's watched marks and Trakt connection are private to them inside Marrow.

To remove everything, delete Marrow's data folder.

## Questions

Open an issue at [github.com/usersaynoso/Marrow](https://github.com/usersaynoso/Marrow/issues).
