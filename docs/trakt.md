# Trakt

Marrow can keep what you have watched in step with your account on [Trakt](https://trakt.tv), both ways. Each person connects their own account. Nobody else sees it, admins included.

Marrow uses Trakt but is not endorsed or certified by Trakt.

## Connecting

1. Open Settings, Account and find **Trakt**.
2. Press **Connect**. Marrow shows a code.
3. Press **Open Trakt**, sign in there and enter the code.
4. Go back to Marrow. It notices by itself, and the first sync starts.

**Disconnect**, in the same place, stops the syncing. Everything stays marked as it is, in Marrow and on Trakt.

If Trakt turns you down even though you approved it, the Trakt app Marrow uses may not be open to your account yet. New Trakt apps only work for their owner and the people the owner has invited. An admin can use their own app instead: see below.

## What is synced

Films and episodes you have watched, with the date, and marks you take off again.

- **Changes in Marrow** go to Trakt a few seconds later. If Trakt cannot be reached, they go with a later sync, so nothing is lost.
- **Changes on Trakt** arrive within about an hour, or at once with **Sync now**.
- **Titles you add later** pick up what Trakt already knows about them at the next sync.

Not synced: ratings, watchlists, collections, what you are playing right now, and how far you have got in something. Titles that are not in your library are left alone.

## When the two disagree

| In Marrow | On Trakt | What happens |
| --- | --- | --- |
| Watched | Watched | Nothing, except that Marrow keeps the later date. Playing something again from part-way to the end adds that viewing to Trakt. |
| Watched | Not there | It is added to Trakt. |
| Not marked | Watched | It is marked in Marrow. |
| Unmarked since Trakt's viewing | Watched | It is taken off Trakt. |
| Unmarked, then watched again on Trakt | Watched | It is marked in Marrow again. |
| Watched, not touched since the last sync | Taken off | It is unmarked in Marrow. |
| Watched again since the last sync | Taken off | It stays marked, and is added to Trakt. |

**The first sync only adds.** Whatever either side has watched, both end up with. Nothing is unmarked on either side.

Good to know:

- Taking a mark off removes every viewing of that film or episode from Trakt. Trakt offers apps no way to remove just the last one without looking each one up.
- If Trakt's answer looks incomplete, Marrow unmarks nothing and reads it again later.
- Episodes are matched by the season and number they aired with, whatever order the series is shown in. An episode Trakt numbers differently is skipped or, if the number exists on both sides, matched by that number.
- If Trakt does not know a title, it stays marked in Marrow and is not sent again.

## If it stops working

The Trakt section says what is wrong. **Needs reconnecting** means Trakt no longer accepts the connection, for example because you removed Marrow under Connected apps on Trakt. Press **Connect again**. Marrow leaves Trakt alone until you do.

## Using your own Trakt app

Released versions of Marrow come with a Trakt app of their own. A version you build yourself does not, and you may prefer your own anyway. An admin sets it under Settings, Trakt:

1. Create an app at [trakt.tv/oauth/applications/new](https://trakt.tv/oauth/applications/new).
2. Enter `urn:ietf:wg:oauth:2.0:oob` as its redirect URI. If Trakt insists on a web address, use any address of yours, and enter the same one in Marrow. It is never opened.
3. Copy the client ID to Marrow. Copy the client secret too if Trakt gives you one.

Changing the app means everyone has to connect again. The same page has a switch that turns Trakt off for the whole server.

## Privacy

Once you connect, Marrow sends Trakt:

- the films and episodes you watch in Marrow, by their TMDB, TVDB or IMDb numbers, and when you watched them;
- the ones you unmark;
- Marrow's version number and, as with any website, your server's internet address.

It does not send file names, your Marrow user name, or anything about titles you have not watched. Nothing is sent for people who have not connected.

The first sync sends everything you have already marked as watched in Marrow.

Marrow keeps your Trakt user name and the keys to the connection. The keys are encrypted, and never appear in the interface, the logs, the audit log or the support bundle. They are in backups in their encrypted form.
