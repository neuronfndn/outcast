#!/bin/sh
# Clones one repo many times at once from a Cast limited to 1 vCPU and 1 GB of
# RAM. Clients run in a second container that has no such limits.
# Usage: test/load/run.sh [clones] [megabytes]
set -eu
cd "$(dirname "$0")/../.."
out=$(mktemp -d)
name=outcast-load-$$
trap 'docker rm -f "$name" >/dev/null 2>&1 || true; rm -rf "$out"' EXIT

arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o "$out/outcast" ./cmd/outcast
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go test -c -o "$out/e2e.test" ./test/e2e
cp test/load/Dockerfile "$out"
docker build -q -t outcast-load "$out" >/dev/null

docker run -d --name "$name" --cpus=1 --memory=1g --memory-swap=1g outcast-load outcast >/dev/null
code=
for _ in 1 2 3 4 5 6 7 8 9 10; do
	code=$(docker logs "$name" 2>&1 | sed -n 's|.*/-/setup/\([a-z2-7]*\).*|\1|p' | tail -1)
	[ -n "$code" ] && break
	sleep 1
done
[ -n "$code" ] || { docker logs "$name"; exit 1; }

status=0
docker run --rm --network "container:$name" -e OUTCAST_LOAD_SETUP="$code" -e OUTCAST_LOAD_CLONES="${1:-50}" -e OUTCAST_LOAD_MB="${2:-100}" \
	outcast-load e2e.test -test.run '^TestLoad$' -test.v -test.timeout 60m || status=$?

echo "server memory:"
docker exec "$name" sh -c 'echo "  peak $(($(cat /sys/fs/cgroup/memory.peak) / 1048576)) MB (includes page cache)"; sed "s/^/  /" /sys/fs/cgroup/memory.events'
kills=$(docker exec "$name" sh -c "sed -n 's/^oom_kill //p' /sys/fs/cgroup/memory.events")
if [ "$kills" != 0 ]; then echo "FAIL: $kills processes were killed for lack of memory"; status=1; fi
exit "$status"
