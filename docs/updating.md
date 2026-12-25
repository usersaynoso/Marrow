# Updating

Install the new version and start it. That is all. Marrow brings its own database up to date, from whichever version you had: you never need to step through the versions in between, and there is never anything to do to the database yourself.

## How to update

| You run | Do this |
| --- | --- |
| Docker Compose | `docker compose pull`, then `docker compose up -d` |
| Docker | `docker pull ghcr.io/usersaynoso/marrow:latest`, then remove the container and run it again with the same options. Everything Marrow keeps is in the folder you mounted at `/config` |
| Windows | Run the new `Setup.exe`. It closes Marrow first if it is running, and keeps your choices |
| Mac | Quit Marrow from its menu bar icon, open the new `.dmg` and drag Marrow onto Applications, replacing the old one. Then open it |
| Debian, Ubuntu, Fedora, Red Hat | Install the new `.deb` or `.rpm`. The service is restarted for you if it was running |
| Alpine | Install the new `.apk`, then restart Marrow however you run it |
| Linux archive | Run `./install.sh` from the new archive, then quit Marrow and start it again |

Your data folder, your settings and `/etc/marrow/marrow.env` are kept.

## What happens the first time the new version starts

If the new version needs to change the database:

1. Marrow checks there is room, then puts a copy of the database in the `backups` folder and checks that the copy can be read.
2. It makes the changes and checks the result. Even with a large library this takes seconds.
3. If all is well, it starts. The copy is listed under Settings, Backups as **Before an update**. The newest three are kept.

## If an update fails

The database is left exactly as it was, and Marrow stops with a message saying what went wrong and where the log is. All the changes are made together or not at all, so this holds even if the power goes off half way.

The version you had before still works: install it again and carry on. Please [report the problem](https://github.com/usersaynoso/Marrow/issues). The usual cause is a full disk, and then freeing some space and starting Marrow again is enough.

## Going back to an older version

An older version does not know about changes a newer one has made to the database, so put back the copy Marrow made before the update. Anything done since then, such as titles you have added, is lost.

1. Stop Marrow.
2. Find the copy. It is in the `backups` folder of the data folder, and Settings, Backups lists it as **Before an update**. The name looks like `pre-migration-v4-20261225-101500.db`.
3. Restore it. The name is enough; Marrow looks in the backups folder.

   | You run | Command |
   | --- | --- |
   | Docker | `docker run --rm -v ./config:/config --entrypoint marrowctl ghcr.io/usersaynoso/marrow:latest backup restore NAME` (add the same `--user` you run Marrow with, if any) |
   | Windows | `"%LOCALAPPDATA%\Programs\Marrow\marrowctl.exe" backup restore NAME` |
   | Mac | `/Applications/Marrow.app/Contents/MacOS/marrowctl backup restore NAME` |
   | `.deb`, `.rpm` | `sudo -u marrow env MARROW_DATA_DIR=/var/lib/marrow marrowctl backup restore NAME` |
   | Linux archive | `MARROW_DATA_DIR=~/.local/share/marrow ~/.local/bin/marrowctl backup restore NAME` |

4. Install the older version **before** starting Marrow again. With Docker, name it in place of `latest`, such as `ghcr.io/usersaynoso/marrow:0.1.6`. If the newer version is started first, it updates the database again.

If you use an older version on a newer database by mistake, version 0.1.7 and later stop at once, change nothing, and say which version is needed and which copy to restore. Versions 0.1.0 to 0.1.6 were made before that check: they start, and do not see what the newer version added.
