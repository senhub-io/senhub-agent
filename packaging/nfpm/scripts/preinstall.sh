#!/bin/sh
# Runs before the files are unpacked, so the senhub user and group exist
# when the package manager applies the ownership recorded in the package.
# Mirrors ensureServiceUser in app/service_user_linux.go.
set -e

# Return "unknown" rather than aborting if listener information is unavailable.
every_http_port_taken() {
    tcp_data=$(cat /proc/net/tcp 2>/dev/null) || return 1
    tcp6_data=
    if [ -r /proc/net/tcp6 ]; then
        tcp6_data=$(cat /proc/net/tcp6 2>/dev/null) || tcp6_data=
    fi

    taken_ports=
    while read -r _ local _ state _; do
        if [ "$state" != "0A" ]; then
            continue
        fi
        address=${local%%:*}
        case $address in
            0100007F|00000000|00000000000000000000000000000000|0000000000000000FFFF00000100007F|0000000000000000FFFF000000000000)
                taken_ports="$taken_ports ${local##*:}"
                ;;
        esac
    done <<EOF
$tcp_data
$tcp6_data
EOF

    for port in 8080 8081 8082 8083 8084 8085 8086 8087 8088 8089; do
        port_hex=$(printf '%04X' "$port")
        case " $taken_ports " in
            *" $port_hex "*) ;;
            *) return 1 ;;
        esac
    done
    return 0
}

# Abort a first installation only when the agent would have no HTTP port.
if { [ "${1:-}" = "install" ] && [ -z "${2:-}" ]; } || [ "${1:-}" = "1" ]; then
    if [ -d /run/systemd/system ] &&
        [ ! -e /etc/senhub-agent/agent.yaml ] &&
        [ ! -e /etc/senhub-agent/agent-config.yaml ] &&
        [ ! -e /etc/senhub-agent/strategies.d/00-http.yaml ] &&
        [ ! -e /etc/systemd/system/senhub-agent.service ] &&
        [ ! -e /usr/bin/senhub-agent ] &&
        ! grep -Eqs '^http:' /etc/senhub-agent/strategies.d/*.yaml /etc/senhub-agent/strategies.d/*.yml 2>/dev/null; then
        if every_http_port_taken; then
            printf '%s\n' \
                'senhub-agent: not installed. Ports 8080 to 8089 are all taken on 127.0.0.1, and the agent needs one of them for its HTTP output.' \
                'Free one of them and install again, or write your own /etc/senhub-agent/strategies.d/00-http.yaml with another port first.' >&2
            exit 1
        fi
    fi
fi

# A host set up with `senhub-agent install` runs the old binary from a unit
# in /etc/systemd/system. Stop it before the package unpacks; postinstall
# removes that layout and starts the packaged service.
if [ -f /etc/systemd/system/senhub-agent.service ] && [ -d /run/systemd/system ]; then
    systemctl stop senhub-agent.service || true
fi

# On a first install over a configuration that already exists (left by
# `senhub-agent install`, or kept by an earlier removal), dpkg would stop at
# a conffile prompt and rpm would write the packaged file beside it. Move
# the operator's files aside; postinstall puts them back over the packaged
# defaults.
case "$1" in
    install|1)
        for f in agent.yaml probes.d/00-host.yaml strategies.d/00-http.yaml; do
            if [ -f "/etc/senhub-agent/$f" ]; then
                mv -f "/etc/senhub-agent/$f" "/etc/senhub-agent/$f.pre-package"
            fi
        done
        ;;
esac

SENHUB_USER="senhub"
STATE_DIR="/var/lib/senhub-agent"
LOG_READER_GROUP="adm"

if ! getent group "${SENHUB_USER}" >/dev/null 2>&1; then
    groupadd --system "${SENHUB_USER}"
fi

if ! getent passwd "${SENHUB_USER}" >/dev/null 2>&1; then
    useradd --system --gid "${SENHUB_USER}" \
        --home-dir "${STATE_DIR}" --no-create-home \
        --shell /usr/sbin/nologin "${SENHUB_USER}"
fi

# The eBPF helper runs as its own user, in the senhub group so that the agent
# can read its socket. The unit is shipped disabled; the user exists either way.
EBPF_USER="senhub-ebpf"
if ! getent passwd "${EBPF_USER}" >/dev/null 2>&1; then
    useradd --system --gid "${SENHUB_USER}" \
        --home-dir /nonexistent --no-create-home \
        --shell /usr/sbin/nologin "${EBPF_USER}"
fi

# System-log read access for the filetail probe (syslog:adm 0640 on
# Debian and Ubuntu). Not every distribution has the group, and the
# join is never worth failing an install for.
if getent group "${LOG_READER_GROUP}" >/dev/null 2>&1; then
    if command -v usermod >/dev/null 2>&1; then
        usermod -aG "${LOG_READER_GROUP}" "${SENHUB_USER}" || true
    elif command -v gpasswd >/dev/null 2>&1; then
        gpasswd -a "${SENHUB_USER}" "${LOG_READER_GROUP}" || true
    fi
fi

exit 0
