# Installing

Marrow is a single program with the web interface built in. It listens on port 7373 and keeps its database, encryption key, backups and caches in one data folder.

## The first-run wizard

The first time Marrow starts it asks you to create the admin account. Until that is done nothing else works.

The wizard only answers from the machine Marrow runs on. If you are setting it up from another computer (a server with no screen, or a container), start Marrow with a setup token and type the same token into the wizard:

```bash
MARROW_SETUP_TOKEN=choose-something-long ./marrow
```

Remove the token once the admin account exists. It is not used again.

During the wizard you can choose to trust your home network, which skips sign-in for devices on the same LAN. It is off unless you turn it on, and it never applies to visitors arriving through a tunnel or reverse proxy.

## Docker

```bash
docker run -d --name marrow -p 7373:7373 -v ./config:/config -v /path/to/data:/data ghcr.io/usersaynoso/marrow:latest
```

[deploy/docker-compose.yml](../deploy/docker-compose.yml) has the same thing with comments.

- `/config` holds everything Marrow needs to keep. Back it up.
- Mount your library and your download client's folder under **one** parent (`/data` above), and give the download client the same mount. Finished torrents are hardlinked into the library, which only works within one filesystem and one mount. If they are separate mounts, Marrow copies instead: it works, but uses twice the space while the torrent seeds.
- To watch a download before it has finished (see [Watching a download before it has finished](watching.md)), Marrow must also be able to read the folder your download client keeps *unfinished* downloads in. Sharing only the finished folder is enough for importing, but not for that. Putting both under the one parent above takes care of it.
- The container runs as user 1000. Use `--user` (or `PUID` and `PGID` with the compose file) to match the owner of your media.
- The image includes ffmpeg and cloudflared, for linux/amd64 and linux/arm64.

To build the image yourself:

```bash
make docker
```

## Linux packages

Install the `.deb`, `.rpm` or `.apk` for your architecture. The package:

- installs `marrow` and `marrowctl` in `/usr/bin`;
- creates a `marrow` user;
- installs and starts the `marrow` systemd service;
- keeps data in `/var/lib/marrow` and local settings in `/etc/marrow/marrow.env`.

Install ffmpeg from your distribution as well. Give the `marrow` user write access to your library folders, for example by adding it to the group that owns them.

Removing the package never deletes `/var/lib/marrow`.

## A binary with systemd

Copy `marrow` and `marrowctl` to `/usr/bin`, [marrow.service](../deploy/systemd/marrow.service) to `/etc/systemd/system/`, and create the user and data folder:

```bash
sudo useradd --system --home-dir /var/lib/marrow --shell /usr/sbin/nologin marrow
```

```bash
sudo systemctl enable --now marrow
```

The unit runs Marrow with no extra privileges and a read-only view of the system folders.

## As a program on your own computer

On Windows, a Mac or a Linux desktop, Marrow installs like any other program. It still runs in your browser; what the program adds is:

- an icon in the menu bar (Mac), the notification area (Windows) or the system tray (Linux), to open Marrow and to quit it;
- **Start Marrow when I sign in**, which starts it quietly in the background;
- opening Marrow in the browser when you launch it while it is already running, instead of starting a second copy.

Both the icon and starting at sign-in are optional. Change them from the icon's menu, or in Marrow under Settings, About, This computer. Turning the icon off takes effect the next time Marrow starts.

| | Windows | Mac | Linux desktop |
| --- | --- | --- | --- |
| Download | `…-Windows-64-bit-Setup.exe` | `…-macOS-Apple-Silicon.dmg` or `…-macOS-Intel.dmg` | the archive, then `./install.sh` |
| Program | `%LOCALAPPDATA%\Programs\Marrow` | `/Applications/Marrow.app` | `~/.local/bin` |
| Your data | `%LOCALAPPDATA%\Marrow` | `~/Library/Application Support/Marrow` | `~/.local/share/marrow` |
| Log | `logs\marrow.log` in the data folder | `logs/marrow.log` in the data folder | the terminal, if started from one |
| Remove it | Settings, Apps, Marrow, Uninstall | drag the app to the Bin | `./install.sh uninstall` |

Removing the program never deletes your data folder.

### Windows

Run the `Setup.exe`. It installs for you alone, without an administrator password, and lets you choose the Start menu entry, a desktop shortcut, starting at sign-in and the icon. Running a newer `Setup.exe` over an old one updates Marrow and keeps your choices.

The installer is not signed. If Windows says "Windows protected your PC", choose **More info**, then **Run anyway**.

`marrowctl.exe` is installed next to the program for recovery commands, since `marrow.exe` has no console window:

```
"%LOCALAPPDATA%\Programs\Marrow\marrowctl.exe" auth reset
```

The Windows program compiles and is published, but it has not been tested on a Windows machine. Hardlinks need the library and downloads on the same NTFS volume. Treat it as experimental.

If you used an earlier release, which was a zip with a `data` folder beside `marrow.exe`: quit Marrow, then move what is inside that `data` folder into `%LOCALAPPDATA%\Marrow` before starting the installed program.

### Mac

Open the `.dmg` and drag Marrow onto Applications. The app is not signed by Apple, so the first time macOS refuses to open it: go to System Settings, Privacy & Security, find the message about Marrow and choose **Open Anyway**.

Install ffmpeg with `brew install ffmpeg`; the app looks in Homebrew's folders for it.

Recovery commands are inside the app:

```bash
/Applications/Marrow.app/Contents/MacOS/marrowctl auth reset
```

For a Mac used as a server, where launchd should restart Marrow if it stops and no icon is wanted, use [this launch agent](../deploy/launchd/io.github.usersaynoso.marrow.server.plist) instead of the switch in the app. It runs `marrow serve`, the plain server.

### Linux desktop

With a `.deb`, `.rpm` or `.apk` installed, Marrow is already in your applications menu. The service the package installed stays the server; the menu entry opens it in the browser and shows an icon for it, whose **Show this icon when I sign in** brings the icon back each time.

Without a package, unpack the archive and run `./install.sh`. That installs Marrow for you alone, and the menu entry then runs the server itself (`marrow desktop`) with your data in `~/.local/share/marrow`. To use `marrowctl` with that data, tell it where it is:

```bash
MARROW_DATA_DIR=~/.local/share/marrow marrowctl auth reset
```

The icon needs a system tray. GNOME has none of its own: add the "AppIndicator and KStatusNotifierItem Support" extension, or do without the icon. Marrow runs the same either way.

## Behind a reverse proxy

Marrow works behind nginx, Caddy, Traefik and the like. Three things matter:

1. Set `MARROW_BASE_URL` to the public address, such as `https://marrow.example.com`.
2. Under Settings, Authentication, list your proxy's address under **Trusted proxy CIDRs**. Marrow only believes `X-Forwarded-For` and similar headers from addresses on that list, so nobody can pretend to be on your home network by sending the header themselves.
3. Let the proxy pass long-lived connections: the interface uses Server-Sent Events at `/api/v1/events`, and playback uses range requests. With nginx, turn off `proxy_buffering` for Marrow.

If you only want remote access and have no proxy, use the built-in Cloudflare Tunnel instead: Settings, Remote access.

## Updating

Settings, About says when a newer version is out, with the steps for your system. With Docker, fetching the new image is not enough: the container has to be made again from it. Marrow updates its own database, takes a copy of it first, and puts everything back if that fails. [Updating](updating.md) has the steps for each system and how to go back to an older version.
