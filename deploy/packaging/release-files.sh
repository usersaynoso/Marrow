#!/bin/sh
# Turns the build output in dist/ into the files attached to a release, named
# so anyone can tell which one is for their computer:
#
#   Marrow-0.1.3-macOS-Apple-Silicon.dmg
#   Marrow-0.1.3-Windows-64-bit-Setup.exe
#   Marrow-0.1.3-Debian-Ubuntu-Intel-AMD.deb   ... and so on, 13 in all.
#
# Run from the repository root after "make dist", "make installer" and "make
# package" (amd64 and arm64):   deploy/packaging/release-files.sh v0.1.3
#
# The two Mac disk images can only be built on a Mac ("make mac-app"), and
# must already be in dist/ under their release names; the Release workflow
# builds them on a Mac runner first. To rehearse the rest on another system,
# set SKIP_MAC=1.
#
# It removes the per-platform build folders and nfpm's own file names as it
# goes, so dist/ ends up holding the 13 release files and nothing else. It
# fails if any of the 13 is missing. The names are listed in docs/releasing.md;
# change both together.
set -eu

[ $# -eq 1 ] || { echo "usage: $0 v0.1.x" >&2; exit 2; }
V=${1#v}
cd dist

# build folder -> what a person calls that system
label() {
  case "$1" in
    linux-amd64)   echo Linux-Intel-AMD-64-bit ;;
    linux-arm64)   echo Linux-ARM-64-bit ;;
    linux-arm)     echo Linux-ARM-32-bit ;;
    *) echo "unknown platform folder: $1" >&2; exit 1 ;;
  esac
}

for d in */; do
  d=${d%/}
  case "$d" in
    linux-*)
      # An archive: the programs, an installer for one person's desktop, and
      # the service files for a whole machine.
      name="Marrow-$V-$(label "$d")"
      cp ../README.md "$d"/
      [ -f ../LICENSE ] && cp ../LICENSE "$d"/
      cp ../deploy/systemd/marrow.service ../deploy/systemd/marrow.env "$d"/
      cp ../deploy/linux/install.sh ../deploy/linux/marrow.desktop ../deploy/packaging/icons/marrow.png "$d"/
      mv "$d" "$name"
      tar -czf "$name.tar.gz" "$name"
      rm -rf "$name"
      ;;
    windows-amd64)
      # The installer carries both programs; nothing else is published.
      [ -f "$d/Marrow-Setup.exe" ] || { echo "missing the Windows installer: run make installer" >&2; exit 1; }
      mv "$d/Marrow-Setup.exe" "Marrow-$V-Windows-64-bit-Setup.exe"
      rm -rf "$d"
      ;;
    darwin-*)
      # Built without a menu bar icon; the Mac app comes from "make mac-app".
      rm -rf "$d"
      ;;
    *) echo "unknown platform folder: $d" >&2; exit 1 ;;
  esac
done

# nfpm's own names (marrow_0.1.3_amd64.deb, marrow-0.1.3-1.aarch64.rpm ...)
pkg() { # pkg <glob> <new name>
  set -- "$2" $1
  [ -f "$2" ] || { echo "missing package for $1" >&2; exit 1; }
  mv "$2" "$1"
}
pkg "marrow_${V}_amd64.deb"      "Marrow-$V-Debian-Ubuntu-Intel-AMD.deb"
pkg "marrow_${V}_arm64.deb"      "Marrow-$V-Debian-Ubuntu-ARM.deb"
pkg "marrow-${V}-*.x86_64.rpm"   "Marrow-$V-Fedora-RedHat-Intel-AMD.rpm"
pkg "marrow-${V}-*.aarch64.rpm"  "Marrow-$V-Fedora-RedHat-ARM.rpm"
pkg "marrow_${V}_x86_64.apk"     "Marrow-$V-Alpine-Intel-AMD.apk"
pkg "marrow_${V}_aarch64.apk"    "Marrow-$V-Alpine-ARM.apk"

rm -f nfpm-*.yaml

MAC="Marrow-$V-macOS-Apple-Silicon.dmg Marrow-$V-macOS-Intel.dmg"
want=13
if [ "${SKIP_MAC:-}" = 1 ]; then MAC=; want=11; fi
missing=0
for f in \
  $MAC \
  "Marrow-$V-Windows-64-bit-Setup.exe" \
  "Marrow-$V-Linux-Intel-AMD-64-bit.tar.gz" "Marrow-$V-Linux-ARM-64-bit.tar.gz" "Marrow-$V-Linux-ARM-32-bit.tar.gz" \
  "Marrow-$V-Debian-Ubuntu-Intel-AMD.deb" "Marrow-$V-Debian-Ubuntu-ARM.deb" \
  "Marrow-$V-Fedora-RedHat-Intel-AMD.rpm" "Marrow-$V-Fedora-RedHat-ARM.rpm" \
  "Marrow-$V-Alpine-Intel-AMD.apk" "Marrow-$V-Alpine-ARM.apk"; do
  [ -s "$f" ] || { echo "missing release file: $f" >&2; missing=1; }
done
[ "$missing" -eq 0 ] || exit 1

if command -v sha256sum >/dev/null 2>&1; then sha256sum Marrow-"$V"-*; else shasum -a 256 Marrow-"$V"-*; fi > checksums.tmp
mv checksums.tmp "Marrow-$V-checksums.txt"

n=$(ls | wc -l | tr -d ' ')
[ "$n" -eq "$want" ] || { echo "dist/ should hold $want files, it holds $n:" >&2; ls >&2; exit 1; }
ls -l
