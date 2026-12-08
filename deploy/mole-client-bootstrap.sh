#!/bin/sh
# Start a mole client and make sure the tunnels a deployment wants exist.
#
# Tunnels are defined on the tower against a client id, and the tower allocates that id
# when the daemon registers. So the daemon starts first and `mole tunnel add` follows;
# the tower pushes the new tunnel to the running daemon.
#
# Usage:
#   mole-client-bootstrap.sh <name>=<target>[=<mode>]...
#
# Environment:
#   MOLE_CONFIG     config file passed to every mole invocation (optional)
#   MOLE_USERNAME   when set, signs in first: a client's credential is its user
#                   session, and whoever signs in owns what the client serves
set -eu

TUNNELS="$*"
CONFIG_ARGS=""
if [ -n "${MOLE_CONFIG:-}" ]; then
    CONFIG_ARGS="--config ${MOLE_CONFIG}"
fi

if [ -n "${MOLE_USERNAME:-}" ]; then
    echo "mole-client: signing in as ${MOLE_USERNAME}"
    i=0
    until mole login --tower "${MOLE_TOWER_URL}" >/dev/null 2>&1; do
        i=$((i + 1))
        if [ "$i" -ge 60 ]; then
            echo "mole-client: could not sign in as ${MOLE_USERNAME}" >&2
            exit 1
        fi
        sleep 1
    done
fi

# shellcheck disable=SC2086
mole daemon ${CONFIG_ARGS} &
DAEMON_PID=$!
# Forward a stop to the daemon: as a child, not PID 1, it would otherwise be killed
# abruptly.
trap 'kill -TERM "${DAEMON_PID}" 2>/dev/null || true' TERM INT

# provision defines one tunnel, retrying until the client has registered: `mole tunnel
# add` needs the client id from the state file the daemon writes. The tower answers 409
# for a name this client already has, which is how an existing tunnel is detected.
# Listing would be wrong: before registration there is no client id to scope it to.
provision() {
    spec="$1"
    name="${spec%%=*}"
    rest="${spec#*=}"
    target="${rest%%=*}"
    mode=""
    case "${rest}" in *=*) mode="${rest#*=}" ;; esac

    set -- add "${target}" --name "${name}"
    [ -n "${mode}" ] && set -- "$@" --mode "${mode}"
    [ -n "${CONFIG_ARGS}" ] && set -- "$@" --config "${MOLE_CONFIG}"

    i=0
    while [ "$i" -lt 120 ]; do
        out="$(mole tunnel "$@" 2>&1)" && {
            echo "mole-client: defined tunnel '${name}' -> ${target}"
            return 0
        }
        case "${out}" in
            *"status 409"* | *"already has a tunnel called"*)
                echo "mole-client: tunnel '${name}' is already defined on the tower"
                return 0
                ;;
        esac
        i=$((i + 1))
        sleep 1
    done
    echo "mole-client: could not define tunnel '${name}' -> ${target}: ${out}" >&2
    return 1
}

for spec in ${TUNNELS}; do
    if ! provision "${spec}"; then
        kill -TERM "${DAEMON_PID}" 2>/dev/null || true
        exit 1
    fi
done

wait "${DAEMON_PID}"
