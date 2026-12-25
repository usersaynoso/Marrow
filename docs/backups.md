# Backups and restoring

## What a backup holds

A backup is a zip archive holding a consistent copy of the database: the library, settings, users, history and the encrypted secrets. It does not hold your media files.

It holds the encryption key only if you ask it to (Settings, Backups, **Include the encryption key**), and only when Marrow keeps that key in the data folder.

- With the key inside, a backup restores anywhere, and anyone who gets the file can read the saved passwords and API keys in it. Store it accordingly.
- Without it, keep a separate copy of `master.key`. A backup restored without the right key keeps the library but loses every saved password and API key, which then need typing in again.

Connections to Trakt are in a backup like any other secret. A connection renews itself about once a week, and each renewal replaces the one before, so after restoring an older backup people may have to connect again under Settings, Account.

## When backups are made

- On a schedule: every 24 hours by default, keeping the newest seven. Both are set under Settings, Backups.
- By hand: **Back up now** on the same page, or `marrowctl backup create`.
- Before an update changes the database, automatically. The newest three of these are kept.

Backups you make by hand are never deleted for you. Backups live in the `backups` folder inside the data folder and can be downloaded from the settings page. Copy them somewhere else: a backup on the same disk as the database does not survive that disk failing.

Marrow can notify you when a scheduled backup fails, and the health page warns when the last good one is old.

## Restoring

Restoring replaces the whole database, so it is done from the command line with Marrow stopped.

1. Stop Marrow.
2. Restore the archive:

```bash
marrowctl backup restore /path/to/marrow-backup.zip
```

A name on its own, as Settings, Backups shows it, means a file in the backups folder.

3. Start Marrow.

What the command does:

- It checks the archive is sound before touching anything.
- It refuses an archive made by a newer version of Marrow than the one installed.
- It refuses to run while a server is answering on Marrow's address. `--force` overrides that check; do not use it on a running server.
- It keeps the database it replaced beside the new one, and says where, in case you want it back.
- It puts the encryption key back if the archive has one, and tells you if the archive has none and one is needed.

The `.db` copies taken before updates are restored the same way. [Updating](updating.md#going-back-to-an-older-version) explains going back to an older version, with the command for each system.

In a container:

```bash
docker run --rm -v ./config:/config --entrypoint marrowctl ghcr.io/usersaynoso/marrow:latest backup restore /config/backups/NAME.zip
```

## Moving to another machine

Stop Marrow, copy the whole data folder across, and start Marrow there. If library paths differ on the new machine, change the library folders under Settings, Storage and folders.
