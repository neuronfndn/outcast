#!/bin/sh
# Builds everything that goes out with a release into bin/release: downloads for
# both programs, checksums, and the npm packages. It publishes nothing.
#
#   deploy/release.sh 0.1.0
set -eu
cd "$(dirname "$0")/.."

version=${1#v}
echo "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' || { echo "not a version: $version" >&2; exit 1; }
out=$PWD/bin/release
rm -rf bin/release
mkdir -p bin/release/npm bin/release/tmp
tmp=$out/tmp

build() { # program, os, arch, file
	CGO_ENABLED=0 GOOS=$2 GOARCH=$3 go build -trimpath -ldflags=-s -o "$4" "./cmd/$1"
}

# The licenses of the libraries in a program ask to travel with it.
notices() { # program, os, file
	GOOS=$2 CGO_ENABLED=0 go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' "./cmd/$1" | sort -u | while read -r path v dir; do
		found=
		for f in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE*; do
			[ -f "$f" ] || continue
			found=1
			printf '=== %s %s: %s\n\n' "$path" "$v" "$(basename "$f")"
			cat "$f"
			echo
		done
		[ -n "$found" ] || { echo "no license found for $path" >&2; exit 1; }
	done >"$3"
	if [ "$1" = cast ]; then
		for f in internal/httpd/static/fonts/LICENSE.txt internal/httpd/static/diff/LICENSES.txt; do
			printf '=== %s\n\n' "$f"
			cat "$f"
			echo
		done >>"$3"
	fi
	printf '=== Go\n\n' >>"$3"
	root=$(go env GOROOT)
	cat "$root/LICENSE" >>"$3" 2>/dev/null || cat "$root/../LICENSE" >>"$3" # Homebrew keeps it one up
}

for arch in amd64 arm64; do
	d=$tmp/cast-linux-$arch
	mkdir "$d"
	build cast linux $arch "$d/cast"
	cp deploy/cast.service docs/install.md LICENSE "$d"
	notices cast linux "$d/THIRD-PARTY-LICENSES"
	tar -C "$tmp" -czf "$out/cast-linux-$arch.tar.gz" "cast-linux-$arch"
done

optional=
for t in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64 windows/arm64 windows/amd64; do
	os=${t%/*} arch=${t#*/} exe=outcast
	[ "$os" = windows ] && exe=outcast.exe
	d=$tmp/outcast-$os-$arch
	mkdir "$d"
	build outcast "$os" "$arch" "$d/$exe"
	cp LICENSE "$d"
	notices outcast "$os" "$d/THIRD-PARTY-LICENSES"
	if [ "$os" = windows ]; then
		(cd "$tmp" && zip -qr "$out/outcast-$os-$arch.zip" "outcast-$os-$arch")
	else
		tar -C "$tmp" -czf "$out/outcast-$os-$arch.tar.gz" "outcast-$os-$arch"
	fi

	# npm has its own names for these, and installs only the one that fits.
	nos=$os ncpu=$arch
	[ "$os" = windows ] && nos=win32
	[ "$arch" = amd64 ] && ncpu=x64
	name=@outcasts/cli-$nos-$ncpu
	cp -R "$d" "$out/npm/cli-$nos-$ncpu"
	cat >"$out/npm/cli-$nos-$ncpu/package.json" <<EOF
{
  "name": "$name",
  "version": "$version",
  "description": "The outcast program for $nos on $ncpu. Install @outcasts/cli instead.",
  "license": "SEE LICENSE IN LICENSE",
  "os": ["$nos"],
  "cpu": ["$ncpu"],
  "files": ["$exe", "THIRD-PARTY-LICENSES"],
  "publishConfig": { "access": "public" }
}
EOF
	optional="$optional${optional:+,}
    \"$name\": \"$version\""
done

mkdir "$out/npm/cli"
cp npm/outcast.js npm/README.md LICENSE "$out/npm/cli"
cat >"$out/npm/cli/package.json" <<EOF
{
  "name": "@outcasts/cli",
  "version": "$version",
  "description": "Sign in to a Cast, an Outcast server for Git, and open push requests",
  "keywords": ["outcast", "git", "forge"],
  "license": "SEE LICENSE IN LICENSE",
  "bin": { "outcast": "outcast.js" },
  "files": ["outcast.js"],
  "engines": { "node": ">=18" },
  "publishConfig": { "access": "public" },
  "optionalDependencies": {$optional
  }
}
EOF

# The programs take their own version from Git.
built=$(go version -m "$tmp/cast-linux-amd64/cast" | awk '$1 == "mod" { print $3 }')
[ "$built" = "v$version" ] || echo "Only a trial: the programs say $built. For a release, build the clean tag v$version." >&2

rm -rf bin/release/tmp
cd "$out"
if command -v sha256sum >/dev/null; then sha256sum -- *.tar.gz *.zip; else shasum -a 256 -- *.tar.gz *.zip; fi >SHA256SUMS
ls -l
