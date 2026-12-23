#!/bin/sh
# The data folder (/var/lib/marrow) is never deleted for you: it holds the
# database, the encryption key and the backups.
set -e
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl daemon-reload || true
fi
case "$1" in
    purge)
        echo "Marrow's data is still in /var/lib/marrow. Delete that folder yourself if you no longer want it."
        ;;
esac
