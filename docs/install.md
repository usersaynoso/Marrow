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

## macOS

Copy the binaries to `/usr/local/bin` and install ffmpeg (`brew install ffmpeg`). To start Marrow at login, edit [the launch agent](../deploy/launchd/io.github.usersaynoso.marrow.plist) to hold your user name, copy it to `~/Library/LaunchAgents/` and load it with `launchctl load`.

## Windows

The Windows build compiles and is published, but it has not been tested on a Windows machine for v1.0. Hardlinks need the library and downloads on the same NTFS volume. Treat it as experimental.

## Behind a reverse proxy

Marrow works behind nginx, Caddy, Traefik and the like. Three things matter:

1. Set `MARROW_BASE_URL` to the public address, such as `https://marrow.example.com`.
2. Under Settings, Authentication, list your proxy's address under **Trusted proxy CIDRs**. Marrow only believes `X-Forwarded-For` and similar headers from addresses on that list, so nobody can pretend to be on your home network by sending the header themselves.
3. Let the proxy pass long-lived connections: the interface uses Server-Sent Events at `/api/v1/events`, and playback uses range requests. With nginx, turn off `proxy_buffering` for Marrow.

If you only want remote access and have no proxy, use the built-in Cloudflare Tunnel instead: Settings, Remote access.

## Updating

Replace the binary or pull the new image and restart. Marrow takes a backup of the database before it applies a schema change, and keeps it in the backups folder.
