#!/bin/sh
# Entrypoint for the mole-nginx consumer image. It:
#   1. resolves the tunnel id for MOLE_TUNNEL_NAME by listing tunnels reachable
#      in the configured role (client = owned tunnels, server = all tunnels),
#   2. binds that tunnel to a Unix domain socket via the role's export command,
#   3. waits for the socket to appear, then
#   4. execs nginx, which reverse-proxies HTTP to that socket.
#
# The client role lives in the `mole` binary (export/list are root subcommands);
# the server role lives in `mole-server server`. mole_cmd builds the right
# invocation for the configured role.
#
# Credentials come from env. A client consumes as a USER, so with MOLE_USERNAME set
# it signs in first and the stored session is what subsequent commands use; the
# server role needs an admin MOLE_TOKEN, because registering a server identity
# requires admin. No JSON config file is required for a consumer either way.
set -eu

ROLE="${MOLE_ROLE:-client}"
TUNNEL_NAME="${MOLE_TUNNEL_NAME:-web}"
SOCK="${MOLE_UDS:-/run/mole/web.sock}"

if [ -n "${MOLE_USERNAME:-}" ]; then
    echo "mole-nginx: signing in as $MOLE_USERNAME"
    i=0
    until mole login --tower "$MOLE_TOWER_URL" >/dev/null 2>&1; do
        i=$((i + 1))
        if [ "$i" -ge 60 ]; then
            echo "mole-nginx: could not sign in as $MOLE_USERNAME" >&2
            exit 1
        fi
        sleep 1
    done
fi

# mole_cmd prints the binary + leading subcommands for the configured role, so
# callers can append the actual verb (list/export) and its flags.
mole_cmd() {
    if [ "$ROLE" = "server" ]; then
        echo "mole-server server"
    else
        echo "mole"
    fi
}

mkdir -p "$(dirname "$SOCK")"
rm -f "$SOCK"

echo "mole-nginx: resolving tunnel '$TUNNEL_NAME' as role '$ROLE' via $MOLE_TOWER_URL"

# Poll until the named tunnel is listed (tower up + exporter registered). The
# list output is tab-separated: "<id>\t<name>\t[<mode>]\t(client <cid>)".
TUNNEL_ID=""
i=0
while [ "$i" -lt 120 ]; do
    LINE="$($(mole_cmd) list 2>/dev/null | awk -v n="$TUNNEL_NAME" -F'\t' '$2==n {print $1; exit}')" || true
    if [ -n "$LINE" ]; then
        TUNNEL_ID="$LINE"
        break
    fi
    i=$((i + 1))
    sleep 1
done

if [ -z "$TUNNEL_ID" ]; then
    echo "mole-nginx: tunnel '$TUNNEL_NAME' not found in time" >&2
    exit 1
fi
echo "mole-nginx: tunnel id=$TUNNEL_ID -> $SOCK"

# Export the tunnel to the UDS in the background.
$(mole_cmd) export "$TUNNEL_ID" --uds "$SOCK" &
EXPORT_PID=$!

# Wait for the socket to exist (export listener bound).
i=0
while [ ! -S "$SOCK" ]; do
    if ! kill -0 "$EXPORT_PID" 2>/dev/null; then
        echo "mole-nginx: export process exited before binding socket" >&2
        exit 1
    fi
    i=$((i + 1))
    if [ "$i" -ge 120 ]; then
        echo "mole-nginx: socket $SOCK did not appear in time" >&2
        exit 1
    fi
    sleep 0.5
done
echo "mole-nginx: socket ready, starting nginx"

exec nginx -g 'daemon off;'
