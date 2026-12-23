#!/bin/sh
# Stops the service when the package is removed (not when it is upgraded).
set -e
case "$1" in
    remove | 0)
        if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
            systemctl disable --now marrow || true
        fi
        ;;
esac
