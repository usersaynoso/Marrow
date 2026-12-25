#!/bin/sh
# Installs Marrow for you alone, with no administrator rights: the program in
# ~/.local/bin and an entry in your applications menu.
#
#   ./install.sh             install or update
#   ./install.sh uninstall   remove it again (your library data is kept)
#
# Start it from the applications menu, or run "marrow desktop". Its icon has a
# "Start Marrow when I sign in" switch. Your data is kept in
# ~/.local/share/marrow.
#
# For a server with no screen, use the .deb, .rpm or .apk package instead, or
# marrow.service in this folder: those run Marrow for the whole machine.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
bin="$HOME/.local/bin"
data="${XDG_DATA_HOME:-$HOME/.local/share}"
apps="$data/applications"
icons="$data/icons/hicolor/256x256/apps"
autostart="${XDG_CONFIG_HOME:-$HOME/.config}/autostart/marrow.desktop"

if [ "${1:-}" = uninstall ]; then
    for f in "$bin/marrow" "$bin/marrowctl" "$apps/marrow.desktop" "$icons/marrow.png" "$autostart"; do
        [ ! -e "$f" ] || unlink "$f"
    done
    echo "Marrow was removed. Your data is still in $data/marrow; delete that folder yourself if you no longer want it."
    exit 0
fi

mkdir -p "$bin" "$apps" "$icons"
install -m 0755 "$here/marrow" "$here/marrowctl" "$bin/"
install -m 0644 "$here/marrow.png" "$icons/marrow.png"
# The menu entry names the program by its full path, so it works even when
# ~/.local/bin is not on your PATH.
sed "s|^Exec=marrow |Exec=\"$bin/marrow\" |" "$here/marrow.desktop" > "$apps/marrow.desktop"
if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database "$apps" >/dev/null 2>&1 || true
fi

echo "If Marrow is already running, quit it from its icon and start it again to use this version."
echo "Marrow is installed. Find it in your applications menu, or run: $bin/marrow desktop"
