#!/bin/sh
# Publishes the npm packages in bin/release, which "make sign" has signed. If it
# stops halfway, run it again: it skips what is there already.
#
#   deploy/publish.sh 0.1.1
set -eu
cd "$(dirname "$0")/../bin/release/npm"
version=${1#v}
for p in cast-linux-x64 cast-linux-arm64; do
	grep -q '"signature"' "$p/package.json" || { echo "$p is not signed; run: make sign VERSION=$version" >&2; exit 1; }
done
# cli and cast go last, because they need the others.
for p in *-* cli cast; do
	grep -q "\"version\": \"$version\"" "$p/package.json" || { echo "$p is not $version" >&2; exit 1; }
	if [ "$(npm view "@outcasts/$p@$version" version 2>/dev/null)" = "$version" ]; then
		echo "@outcasts/$p@$version is there already"
		continue
	fi
	npm publish "./$p"
done
