#!/usr/bin/env bash
# Test procedure: senhub-agent-update.path enablement across install/remove/reinstall/upgrade.
#
# The real run happens in the lab with the recette batch; this script is the
# procedure. The rpm package shares the same preremove ($1=0) and must be
# verified the same way in the lab.
#
# Usage: test-reinstall-update-path.sh <path/to/senhub-agent-oss_<v>_<arch>.deb>
# gofmt: not applicable (shell).

set -u

DEB="${1:-}"
if [ -z "$DEB" ] || [ ! -f "$DEB" ]; then
    echo "usage: $0 <senhub-agent-oss .deb>" >&2
    exit 2
fi

ARCH=$(basename "$DEB" | sed -n 's/.*_\([a-z0-9]*\)\.deb$/\1/p')
[ -n "$ARCH" ] || ARCH=$(dpkg-deb -f "$DEB" Architecture 2>/dev/null || echo amd64)

IMAGE="debian:12"
NAME="senhub-reinstall-test-$$"

cleanup() {
    docker rm -f "$NAME" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker run -d --name "$NAME" \
    --tmpfs /run --tmpfs /run/lock \
    -v /sys/fs/cgroup:/sys/fs/cgroup:rw \
    -v "$(cd "$(dirname "$DEB")" && pwd)/$(basename "$DEB"):/pkg.deb:ro" \
    "$IMAGE" /lib/systemd/systemd >/dev/null

# wait for systemd
for _ in $(seq 1 30); do
    if docker exec "$NAME" systemctl is-system-running >/dev/null 2>&1; then
        break
    fi
    sleep 1
done

fail=0
check() { # <case> <expected>
    local case="$1" expected="$2" got
    got=$(docker exec "$NAME" systemctl is-enabled senhub-agent-update.path 2>/dev/null || echo "not-found")
    if [ "$got" = "$expected" ]; then
        echo "ok $case"
    else
        echo "FAIL $case (expected $expected, got $got)"
        fail=1
    fi
}

# 1. fresh install -> enabled
docker exec "$NAME" dpkg -i /pkg.deb >/dev/null 2>&1 || \
    docker exec "$NAME" apt-get -f install -y >/dev/null 2>&1
check "fresh-install-enables-path" enabled

# 2. remove (not purge) + reinstall -> enabled (the fix)
docker exec "$NAME" apt-get remove -y senhub-agent-oss >/dev/null 2>&1
docker exec "$NAME" dpkg -i /pkg.deb >/dev/null 2>&1 || \
    docker exec "$NAME" apt-get -f install -y >/dev/null 2>&1
check "remove-then-reinstall-enables-path" enabled

# 3. purge + reinstall -> enabled
docker exec "$NAME" apt-get purge -y senhub-agent-oss >/dev/null 2>&1
docker exec "$NAME" dpkg -i /pkg.deb >/dev/null 2>&1 || \
    docker exec "$NAME" apt-get -f install -y >/dev/null 2>&1
check "purge-then-reinstall-enables-path" enabled

# 4. operator disables, then upgrade -> stays disabled
docker exec "$NAME" systemctl disable senhub-agent-update.path >/dev/null 2>&1
docker exec "$NAME" apt-get install -y --reinstall senhub-agent-oss >/dev/null 2>&1
check "upgrade-respects-operator-disable" disabled

# 5. operator disabled, then remove (not purge) + reinstall -> STAYS disabled.
#    The opt-out must survive a remove+reinstall, not only an upgrade: the
#    marker is dropped on removal only when the unit was still enabled.
docker exec "$NAME" systemctl disable senhub-agent-update.path >/dev/null 2>&1
docker exec "$NAME" apt-get remove -y senhub-agent-oss >/dev/null 2>&1
docker exec "$NAME" dpkg -i /pkg.deb >/dev/null 2>&1 || \
    docker exec "$NAME" apt-get -f install -y >/dev/null 2>&1
check "disabled-then-remove-reinstall-stays-disabled" disabled

exit "$fail"
