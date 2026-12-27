#!/bin/sh
# deb: $1 = remove | upgrade | deconfigure | failed-upgrade
# rpm: $1 = 0 (erase) | 1 (upgrade)
set -e

case "$1" in
    remove|0) ;;
    *) exit 0 ;;
esac

# rpm erases the replaced edition after unpacking the new one: stopping and
# disabling the service here would undo the new package's postinstall.
if [ "$1" = 0 ] && command -v rpm >/dev/null 2>&1; then
    editions=$(rpm -q senhub-agent senhub-agent-oss 2>/dev/null | grep -vc 'not installed')
    [ "${editions}" -gt 1 ] && exit 0
fi

if [ -d /run/systemd/system ]; then
    # Record whether the update unit was still enabled BEFORE we disable it,
    # so the marker cleanup below can tell a Fleet-managed host (re-enable on
    # reinstall) from an operator who deliberately disabled it (keep disabled).
    update_was_enabled=0
    if systemctl is-enabled --quiet senhub-agent-update.path 2>/dev/null; then
        update_was_enabled=1
    fi
    systemctl stop senhub-agent-update.path senhub-agent-update-reset.timer || true
    systemctl disable senhub-agent-update.path senhub-agent-update-reset.timer || true
    systemctl stop senhub-agent.service || true
    systemctl disable senhub-agent.service || true
    systemctl stop senhub-ebpf.service || true
    systemctl disable senhub-ebpf.service || true
fi

# Files an update keeps beside the binary; the package does not own them.
rm -f /usr/bin/senhub-agent.previous /usr/bin/.senhub-agent.failed /usr/bin/.senhub-agent.new /usr/bin/.senhub-agent.old

# On a real removal/erase (an upgrade exits above), forget the root-update
# marker ONLY if the update unit was still enabled when removal began, so a
# later reinstall or edition switch re-enables it for a Fleet-managed agent.
# If the operator had deliberately disabled it, the marker stays and the
# opt-out survives the reinstall. No systemd (so no state read) keeps the
# marker too, the safe default.
if [ "${update_was_enabled:-0}" = 1 ]; then
    rm -f /var/lib/senhub-agent-update/.root-update-* 2>/dev/null || true
fi

exit 0
