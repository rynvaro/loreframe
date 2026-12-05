#!/bin/sh
# Serve the real LoreFrame binary with the real built web app for the
# creator e2e test, with the fake provider as the model backend.
# Loopback only, throwaway database, fake provider key (no real
# provider). The Go service listens on 127.0.0.1:8081 so it does not
# clash with the offline editor e2e server on 8080. The Go toolchain
# lives in ~/workspace/tools/go; /tmp is only 512M, so build in
# $TMPDIR.
set -eu
export PATH="$HOME/workspace/tools/go/bin:$PATH"
export TMPDIR="${TMPDIR:-$HOME/workspace/tools/tmp}"
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
WORKDIR="$(mktemp -d)"
PROVIDER_PORT=18081
python3 "$ROOT/web/tests-editor/fake-provider.py" "$PROVIDER_PORT" &
PROVIDER_PID=$!
trap 'kill $PROVIDER_PID 2>/dev/null || true' EXIT INT TERM
# Wait for the fake provider to accept connections.
for _ in 1 2 3 4 5 6 7 8 9 10; do
  if python3 -c "import socket; socket.create_connection(('127.0.0.1', $PROVIDER_PORT), 1).close()" 2>/dev/null; then
    break
  fi
  sleep 0.5
done
cd "$ROOT"
go build -o "$WORKDIR/loreframe" ./cmd/loreframe
cd "$ROOT/web"
npm run build
export LOREFRAME_ADDR=127.0.0.1:8081
export LOREFRAME_DB_PATH="$WORKDIR/loreframe.db"
export LOREFRAME_WEB_DIR="$ROOT/web/dist"
export LOREFRAME_ASSET_CATALOG_PATH="$ROOT/assets/catalog.json"
export LLM_BASE_URL="http://127.0.0.1:$PROVIDER_PORT/v1"
export LLM_MODEL=test-model
export LLM_API_KEY=test-key
# No exec: the shell must stay alive so the EXIT trap can stop the
# fake provider when Playwright stops this server.
"$WORKDIR/loreframe" &
SERVER_PID=$!
trap 'kill $PROVIDER_PID $SERVER_PID 2>/dev/null || true' EXIT INT TERM
wait $SERVER_PID
