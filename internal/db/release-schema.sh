#!/bin/sh
# Records the database layout of a release, so that it can never be changed
# afterwards and updating from it is tested for ever. Run it before tagging:
#
#   internal/db/release-schema.sh v0.1.8
#
# It does two things:
#
#   migrations.lock             gets a line for each migration that is new in
#                               this release: number, name, sha256, release
#   testdata/released/v0.1.8.sql  is the database as that release creates it:
#                               its own migrations, in order, and the record
#                               of them in schema_migrations
#
# If the tag already exists, the migrations are read from the tag; that is how
# the files for v0.1.0 to v0.1.6 were made. Otherwise they are read from the
# working tree. It refuses to go on if a migration already in the lock file
# has changed.
set -eu

[ $# -eq 1 ] || { echo "usage: $0 v0.1.x" >&2; exit 2; }
case "$1" in v[0-9]*.[0-9]*.[0-9]*) ;; *) echo "$1 is not a version" >&2; exit 2 ;; esac
release=$1
cd "$(dirname "$0")/../.."
dir=internal/db/migrations
lock=internal/db/migrations.lock
out=internal/db/testdata/released/$release.sql

if git rev-parse -q --verify "refs/tags/$release" >/dev/null; then
    list() { git ls-tree --name-only "$release" "$dir/"; }
    show() { git show "$release:$1"; }
else
    list() { ls "$dir"/*.sql; }
    show() { cat "$1"; }
fi
sum() { if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1; }

mkdir -p "$(dirname "$out")"
[ -f "$lock" ] || echo "# Migrations that have been released. Never edit or remove a line: see release-schema.sh." > "$lock"
new=$(mktemp)
add=$(mktemp)
trap 'rm -f "$new" "$add"' EXIT
{
    echo "-- The database as Marrow $release creates it. Made by internal/db/release-schema.sh; do not edit."
    echo "CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL);"
} > "$new"
for f in $(list); do
    name=$(basename "$f" .sql)
    number=$(echo "${name%%_*}" | sed 's/^0*//')
    hash=$(show "$f" | sum)
    was=$(awk -v n="$number" '$1 == n { print $2, $3 }' "$lock")
    if [ -z "$was" ]; then
        echo "$number $name $hash $release" >> "$add"
    elif [ "$was" != "$name $hash" ]; then
        echo "migration $name has been released already and must not change (see $lock)" >&2
        exit 1
    fi
    {
        echo "-- migration $name"
        show "$f"
        echo "-- end of migration"
        echo "INSERT INTO schema_migrations (version, name, applied_at) VALUES ($number, '$name', 1766000000);"
    } >> "$new"
done
if grep -q "ADD COLUMN app_version" "$new"; then
    echo "UPDATE schema_migrations SET app_version = '$release';" >> "$new"
fi
cat "$add" >> "$lock"
cat "$new" > "$out"
echo "$out"
