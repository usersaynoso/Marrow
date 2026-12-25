#!/bin/sh
# Creates the marrow user and starts the service on a fresh install; restarts
# it on an upgrade, if it was running. Marrow then updates its own database.
set -e

# dpkg passes "configure" and the version being replaced, rpm the number of
# copies now installed.
upgrade=
case "$1" in
    configure) [ -z "$2" ] || upgrade=1 ;;
    [2-9]*) upgrade=1 ;;
esac
# dpkg names the old version after a removal too. The service was switched off
# then, so putting the package back is a fresh start.
if [ -f /var/lib/marrow/.package-removed ]; then
    rm -f /var/lib/marrow/.package-removed
    upgrade=
fi

if ! getent group marrow >/dev/null 2>&1; then
    groupadd --system marrow 2>/dev/null || addgroup -S marrow
fi
if ! getent passwd marrow >/dev/null 2>&1; then
    useradd --system --gid marrow --home-dir /var/lib/marrow --no-create-home --shell /usr/sbin/nologin marrow 2>/dev/null ||
        adduser -S -G marrow -H -h /var/lib/marrow -s /sbin/nologin marrow
fi
mkdir -p /var/lib/marrow
chown marrow:marrow /var/lib/marrow
chmod 0750 /var/lib/marrow
if [ -f /etc/marrow/marrow.env ]; then
    chown root:marrow /etc/marrow/marrow.env
fi

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl daemon-reload
    # Someone who has turned the service off does not want it back on.
    if [ -n "$upgrade" ] || systemctl is-enabled --quiet marrow 2>/dev/null; then
        systemctl try-restart marrow || true
        systemctl is-active --quiet marrow || echo "Marrow is up to date. Its service is not running; to start it: systemctl enable --now marrow"
    else
        systemctl enable --now marrow || true
        echo "Marrow is running. Open http://localhost:7373 on this machine to finish setting it up."
    fi
fi
