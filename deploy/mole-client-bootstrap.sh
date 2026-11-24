#!/bin/sh
# Start a mole client and make sure the tunnels a deployment wants exist.
#
# The tower is the single source of truth for tunnels, so a deployment cannot declare
# one in the client's config file: it has to ASK THE TOWER for it. That is what this
# script does, and it explains the ordering, which is the only subtle part.
#
# A tunnel is defined against a CLIENT ID, and the tower is what allocates one. So the
# daemon starts FIRST and registers -- that is the moment this machine has an id at all
# -- and only then can `mole tunnel add` name it. The daemon needs no restart to pick
# the tunnel up: the tower pushes the new assignment down the connection it is already
# holding.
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
# Forward a stop to the daemon: it is a child rather than PID 1 here, so it would
# otherwise be killed abruptly instead of shutting down.
trap 'kill -TERM "${DAEMON_PID}" 2>/dev/null || true' TERM INT

# provision defines one tunnel, retrying until the client has registered.
#
# `mole tunnel add` needs a client id, which comes from the state file the daemon writes
# once the tower issues one, so the first attempts legitimately fail and are retried.
#
# `tunnel add` is also what decides whether the tunnel is already there: the tower
# answers 409 CONFLICT for a name this CLIENT already has, which is exactly the question
# being asked. Listing instead would be wrong -- before registration there is no client
# id to scope a listing to, so a same-named tunnel on somebody else's client would read
# as ours.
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
