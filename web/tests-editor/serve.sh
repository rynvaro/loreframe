#!/bin/sh
# Serve the real LoreFrame binary with the real built web app for the
# editor e2e tests. Loopback only, throwaway database, offline mode
# (no LLM_MODEL, so dialogue/creator messages fail execution_failed
# and manual editing is exercised instead). The Go toolchain lives in
# ~/workspace/tools/go; /tmp is only 512M, so build in $TMPDIR.
set -eu
export PATH="$HOME/workspace/tools/go/bin:$PATH"
export TMPDIR="${TMPDIR:-$HOME/workspace/tools/tmp}"
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
WORKDIR="$(mktemp -d)"
cd "$ROOT"
go build -o "$WORKDIR/loreframe" ./cmd/loreframe
cd "$ROOT/web"
npm run build
export LOREFRAME_ADDR=127.0.0.1:8080
export LOREFRAME_DB_PATH="$WORKDIR/loreframe.db"
export LOREFRAME_WEB_DIR="$ROOT/web/dist"
export LOREFRAME_ASSET_CATALOG_PATH="$ROOT/assets/catalog.json"
exec "$WORKDIR/loreframe"
