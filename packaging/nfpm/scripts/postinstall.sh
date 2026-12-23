#!/bin/sh
# deb: $1 = configure, $2 = previously configured version (empty on a fresh install)
# rpm: $1 = number of installed instances after this one (1 fresh, 2 upgrade)
set -e

fresh=0
case "$1" in
    configure) [ -z "$2" ] && fresh=1 ;;
    1) fresh=1 ;;
esac

http_restored=0
for f in agent.yaml probes.d/00-host.yaml strategies.d/00-http.yaml; do
    if [ -f "/etc/senhub-agent/$f.pre-package" ]; then
        mv -f "/etc/senhub-agent/$f.pre-package" "/etc/senhub-agent/$f"
        if [ "$f" = "strategies.d/00-http.yaml" ]; then
            http_restored=1
        fi
    fi
done

# Take over from `senhub-agent install`. Its unit in /etc/systemd/system
# shadows the packaged one and keeps running /usr/local/bin/senhub-agent,
# so both go. Configuration, agent key, secrets and data are not touched.
legacy_unit=/etc/systemd/system/senhub-agent.service
legacy_bin=/usr/local/bin/senhub-agent
migrated=0
if [ -f "${legacy_unit}" ]; then
    migrated=1
    if [ -d /run/systemd/system ]; then
        systemctl stop senhub-agent.service || true
        systemctl disable senhub-agent.service || true
    fi
    if [ -f "${legacy_bin}" ]; then
        mkdir -p /var/lib/senhub-agent
        mv -fT "${legacy_bin}" /var/lib/senhub-agent/senhub-agent.pre-package
    fi
    rm -f "${legacy_unit}"
    # A root install left root-owned files the packaged (senhub) unit
    # could not read.
    chown -R senhub:senhub /etc/senhub-agent /var/lib/senhub-agent /var/log/senhub-agent || true
    # A monolithic config already carries probes and outputs; the packaged
    # fragments would add a second set.
    if grep -Eq '^(probes|storage):' /etc/senhub-agent/agent.yaml 2>/dev/null; then
        rm -f /etc/senhub-agent/probes.d/00-host.yaml /etc/senhub-agent/strategies.d/00-http.yaml
    fi
fi

# Default fragments the agent adds on a multi-file install. The packaged
# unit runs with /etc read-only, so the agent cannot write them itself:
# they are written here, under the same rules (no file, no *.disabled
# twin, no probe of that type configured elsewhere).
add_default_fragment() {
    file=/etc/senhub-agent/probes.d/$1
    # The directory belongs to the service user: never write through a link
    # it may have planted, and create the file only if it does not exist.
    [ -e "${file}" ] || [ -L "${file}" ] || [ -e "${file}.disabled" ] || [ -L "${file}.disabled" ] && return 0
    grep -Eqs "^[[:space:]]*type:[[:space:]]*\"?$2\"?[[:space:]]*$" /etc/senhub-agent/probes.d/*.yaml && return 0
    header="# $3 Rename to *.disabled to
# turn it off (it is added once per host: deleting it also works)."
    if [ -n "${5:-}" ]; then
        # Written disabled, with the reason: an enabled probe would fail
        # every cycle.
        file="${file}.disabled"
        header="# $3
# Written disabled: $5"
    fi
    ( umask 077; set -C; cat > "${file}" ) 2>/dev/null <<FRAGMENT || true
${header}

- name: $4
  type: $2
  params:
    interval: 60
FRAGMENT
    [ -f "${file}" ] && [ ! -L "${file}" ] && chown -h senhub:senhub "${file}" 2>/dev/null || true
}
# senhub_can_use_socket says whether the service user can read and write a
# socket. This script runs as root, which always can; the service does not.
# Without runuser or su to ask, it answers yes, as before.
senhub_can_use_socket() {
    if command -v runuser >/dev/null 2>&1; then
        runuser -u senhub -- test -r "$1" -a -w "$1" 2>/dev/null
        return
    fi
    if command -v su >/dev/null 2>&1; then
        su -s /bin/sh -c "test -r '$1' -a -w '$1'" senhub 2>/dev/null
        return
    fi
    return 0
}
# Once per host: an upgrade after this one must not bring back a fragment
# the operator deleted. The opt-out the agent honours is honoured here too.
defaults_marker=/var/lib/senhub-agent/.default-probes-0.6.4
defaults_off=0
if command -v systemctl >/dev/null 2>&1 && \
    systemctl show -p Environment senhub-agent.service 2>/dev/null | grep -qi 'SENHUB_DEFAULT_PROBES=off'; then
    defaults_off=1
fi
if [ "${defaults_off}" = 0 ] && [ ! -e "${defaults_marker}" ] && [ ! -L "${defaults_marker}" ] && [ -d /etc/senhub-agent/probes.d ] && \
    ! grep -Eq '^(probes|storage):' /etc/senhub-agent/agent.yaml 2>/dev/null; then
    if [ -d /run/systemd/system ]; then
        add_default_fragment 05-services.yaml systemd "Default OS service supervisor probe." services
    fi
    if [ -S /var/run/docker.sock ]; then
        swarm_off=""
        if ! senhub_can_use_socket /var/run/docker.sock; then
            swarm_off="the senhub user cannot open /var/run/docker.sock. Add it to
# the socket's group (usermod -aG docker senhub), restart the service, then
# rename this file without .disabled."
        fi
        add_default_fragment 06-swarm.yaml swarm "Default Docker Swarm probe (declares overlay networks on a manager)." swarm "${swarm_off}"
    fi
    mkdir -p /var/lib/senhub-agent
    ( umask 077; set -C; : > "${defaults_marker}" ) 2>/dev/null || true
    chown -h senhub:senhub "${defaults_marker}" 2>/dev/null || true
fi

# dpkg preserves the owner of anything an operator created before
# installation; the senhub agent might then not read it or add its key.
if [ "$fresh" = 1 ]; then
    for path in /etc/senhub-agent \
        /etc/senhub-agent/agent.yaml \
        /etc/senhub-agent/probes.d \
        /etc/senhub-agent/probes.d/00-host.yaml \
        /etc/senhub-agent/strategies.d \
        /etc/senhub-agent/strategies.d/00-http.yaml
    do
        if [ ! -e "$path" ] || [ -L "$path" ]; then
            continue
        fi
        chown -h senhub:senhub "$path" 2>/dev/null || :
    done
fi

# The shipped config carries an empty agent key; the agent refuses to start
# without one. Each host gets its own, and an operator-set key is never
# touched. Written in place (cat >) so owner and mode survive.
cfg=/etc/senhub-agent/agent.yaml
if [ -f "${cfg}" ] && [ ! -L "${cfg}" ] && grep -q '^  key: ""' "${cfg}"; then
    key=$(cat /proc/sys/kernel/random/uuid)
    tmp=$(mktemp)
    sed "s/^  key: \"\"/  key: \"${key}\"/" "${cfg}" > "${tmp}"
    cat "${tmp}" > "${cfg}"
    rm -f "${tmp}"
fi

# No running systemd (image build, chroot): nothing to register or start.
[ -d /run/systemd/system ] || exit 0

# ReadWritePaths in the root update unit requires this directory to exist.
install -d -m 0755 /etc/systemd/system/senhub-agent.service.d
systemctl daemon-reload || true

# The root update path unit is enabled once per host, on the install or the
# first upgrade that brings it. An operator who disables it afterwards keeps
# it disabled: the marker records that the choice was offered. The marker
# lives in a directory only root can write; /var/lib/senhub-agent belongs to
# the service user, who could plant a link there for root to follow.
root_dir=/var/lib/senhub-agent-update
root_update_marker="${root_dir}/.root-update-0.7.2"
if [ ! -L "${root_dir}" ]; then
    install -d -m 0700 -o root -g root "${root_dir}"
    chmod 0700 "${root_dir}"
fi
if [ ! -L "${root_dir}" ] && [ ! -e "${root_update_marker}" ] && [ ! -L "${root_update_marker}" ]; then
    systemctl enable --now senhub-agent-update.path senhub-agent-update-reset.timer || true
    ( umask 077; set -C; : > "${root_update_marker}" ) || true
else
    systemctl try-restart senhub-agent-update.path || true
    systemctl try-restart senhub-agent-update-reset.timer || true
fi

http_notice=
# Always run for a fresh, non-migrated installation. Only the file the
# package has just written is changed; an operator's file or a file from
# an earlier installation is only checked.
if [ "$fresh" -eq 1 ] && [ "$migrated" -eq 0 ]; then
    choose_mode="--check"
    if [ "$http_restored" -eq 0 ] &&
        ! grep -Eqs '^(probes|storage):' /etc/senhub-agent/agent.yaml 2>/dev/null; then
        other_http=0
        for f in /etc/senhub-agent/strategies.d/*.yaml /etc/senhub-agent/strategies.d/*.yml; do
            if [ -f "$f" ] && [ "$f" != "/etc/senhub-agent/strategies.d/00-http.yaml" ] &&
                grep -Eqs '^http:' "$f"; then
                other_http=1
                break
            fi
        done
        if [ "$other_http" -eq 0 ]; then
            choose_mode=
        fi
    fi
    # A failure here does not fail the installation: an unconfigured
    # package would block the host's package manager.
    if http_output=$(/usr/bin/senhub-agent config choose-http-port ${choose_mode:+"$choose_mode"} 2>&1); then
        http_status=0
    else
        http_status=$?
    fi
    case $http_status in
        0|2) http_notice=$(printf '%s\n' "$http_output" | sed '/^Restart the service/d') ;;
        *) http_notice= ;;
    esac
fi

if [ "${fresh}" = 1 ] || [ "${migrated}" = 1 ]; then
    systemctl enable senhub-agent.service || true
    # restart, not start: an edition switch on rpm leaves the replaced
    # edition running (its stop is skipped, see preremove.sh).
    systemctl restart senhub-agent.service || true
else
    # Upgrade: pick up the new binary. A stopped service stays as the
    # operator left it.
    systemctl try-restart senhub-agent.service || true
fi

# The eBPF helper is never enabled here: the operator does it with
# `systemctl enable --now senhub-ebpf`. One that is already running only
# picks up its new binary.
systemctl try-restart senhub-ebpf.service || true

if [ -n "${http_notice:-}" ]; then
    printf 'senhub-agent: %s\n' "$http_notice"
fi

exit 0
