#!/bin/sh
# Builds the Mac app and packs it into the two disk images a release carries:
#
#   dist/Marrow-0.1.3-macOS-Apple-Silicon.dmg
#   dist/Marrow-0.1.3-macOS-Intel.dmg
#
# Each holds Marrow.app, a shortcut to Applications to drag it onto, and
# "Read Me First.txt", which says how to get past the Mac's warning. It has
# to run on a Mac: the menu bar icon is built against macOS itself (cgo), and
# the disk image is made by hdiutil. Run "make web" first, then
#
#   deploy/packaging/macos/build-app.sh v0.1.3
#
# The app is signed "ad hoc", which lets it run on Apple silicon but is not an
# Apple Developer ID: the first time, people have to allow it under System
# Settings, Privacy & Security. "Read Me First.txt" in the disk image and
# docs/install.md tell them how; keep the two in step.
set -eu

[ $# -eq 1 ] || { echo "usage: $0 v0.1.x" >&2; exit 2; }
[ "$(uname -s)" = Darwin ] || { echo "$0 only works on a Mac" >&2; exit 1; }
TAG=$1
V=$(echo "${TAG#v}" | sed -n 's/^\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\).*/\1/p')
[ -n "$V" ] || V=0.1.0
cd "$(dirname "$0")/../../.."
PKG=github.com/usersaynoso/marrow/internal/config
LDFLAGS="-s -w -X $PKG.Version=$TAG -X $PKG.Mode=desktop -X $PKG.TraktClientID=${TRAKT_CLIENT_ID:-}"
WORK=$(mktemp -d)

build() { # build <go arch> <name on the release>
  stage="$WORK/$1"
  app="$stage/Marrow.app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  for cmd in marrow marrowctl; do
    CGO_ENABLED=1 GOOS=darwin GOARCH="$1" go build -trimpath -ldflags "$LDFLAGS" -o "$app/Contents/MacOS/$cmd" "./cmd/$cmd"
  done
  sed "s/@VERSION@/$V/g" deploy/packaging/macos/Info.plist > "$app/Contents/Info.plist"
  cp deploy/packaging/icons/marrow.icns "$app/Contents/Resources/marrow.icns"
  codesign --force --deep --sign - "$app"
  ln -s /Applications "$stage/Applications"
  cp "deploy/packaging/macos/Read Me First.txt" "$stage/Read Me First.txt"
  mkdir -p dist
  hdiutil create -quiet -ov -volname Marrow -srcfolder "$stage" -format UDZO "dist/Marrow-$V-macOS-$2.dmg"
}

build arm64 Apple-Silicon
build amd64 Intel
ls -l dist/*.dmg
