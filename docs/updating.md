# Updating

Install the new version and start it. That is all. Marrow brings its own database up to date, from whichever version you had: you never need to step through the versions in between, and there is never anything to do to the database yourself.

## How to update

Marrow tells you when a newer version is out, under Settings, About, with these same steps for your system. The files are on the [releases page](https://github.com/usersaynoso/Marrow/releases).

### Docker

Fetching a new image does not change a container that is already running. The container has to be made again from the new image, and that goes for the `latest` tag too. With Podman, the commands are the same with `podman` in place of `docker`.

**If you use Docker Compose:**

1. Open a terminal in the folder with your compose file. If the file names a version of Marrow, change it to the new one.
2. Fetch the new image:

   ```bash
   docker compose pull
   ```

3. Make the container again from it and start it:

   ```bash
   docker compose up -d
   ```

**If you started Marrow with `docker run`:**

1. Find the name of the container with `docker ps`. The commands below use `marrow` as an example.
2. Have the command you first started it with to hand. If you no longer have it, this shows the folders, ports and settings in use. Your library and settings are in the folder mounted at `/config`:

   ```bash
   docker inspect marrow
   ```

3. Fetch the new image:

   ```bash
   docker pull ghcr.io/usersaynoso/marrow:latest
   ```

4. Stop the old container:

   ```bash
   docker stop marrow
   ```

5. Remove it. The folder mounted at `/config` is kept, because it is outside the container:

   ```bash
   docker rm marrow
   ```

6. Start Marrow with the same command as before. If that command named a version, put the new one in its place.

**On Kubernetes**, set the new image in your deployment and apply it. If the deployment uses `latest`, restart it instead: `kubectl rollout restart deployment/marrow`, with your own name for it.

### Windows

1. Download the new `Setup.exe`.
2. Open it and follow it through. It closes Marrow if it is running, and keeps your choices. If Windows says "Windows protected your PC", choose **More info**, then **Run anyway**.
3. Open Marrow from the Start menu if it is not running already.

### Mac

1. Download the new `.dmg` for your Mac.
2. Quit Marrow from its menu bar icon. If you have turned the icon off, quit `marrow` in Activity Monitor.
3. Open the disk image and drag Marrow onto Applications. Choose **Replace** when asked.
4. Open Marrow from Applications. If macOS refuses, go to System Settings, Privacy & Security, and choose **Open Anyway**.

If you use the [launch agent](install.md#mac) for a Mac server, stop Marrow with `launchctl unload ~/Library/LaunchAgents/io.github.usersaynoso.marrow.server.plist` in step 2, and use `launchctl load` with the same file in step 4.

### Linux packages

Download the new package, then install it from the folder it is in.

| Package | Command |
| --- | --- |
| `.deb` (Debian, Ubuntu) | `sudo apt install ./Marrow-….deb` |
| `.rpm` (Fedora, Red Hat) | `sudo dnf install ./Marrow-….rpm` |
| `.apk` (Alpine) | `apk add --allow-untrusted ./Marrow-….apk`, as root |

With `.deb` and `.rpm`, Marrow is restarted for you if its service was running. On Alpine, stop Marrow and start it again the way you usually do.

### Linux archive

If you ran `install.sh`:

1. Download the new archive and unpack it.
2. Quit Marrow from its icon. If it has no icon, `pkill -x marrow` stops it.
3. Run `./install.sh` in the new folder.
4. Open Marrow from your applications menu.

If you run `marrow` yourself, or as a service you set up by hand:

1. Download the new archive and unpack it.
2. Stop Marrow.
3. Copy `marrow` and `marrowctl` from the new folder over the ones you use now. Leave your data folder where it is.
4. Start Marrow again, from the same place and in the same way as before.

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
