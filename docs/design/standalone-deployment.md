# Standalone release

Build a single executable on a machine with the repository's Go and Node.js
toolchains:

```sh
make release
```

Copy only `dist/loreframe` to a machine with the same target OS and
architecture. No Go, Node.js, Docker, external SQLite installation, or
adjacent web/catalog files are needed at runtime. The build tag embeds the
production web bundle and approved catalog/SVG files without extracting them
to disk. The untagged development commands (`make run-app`, `make run`, and
`make test`) still work without prebuilt frontend files.

Set an absolute database path outside the binary's installation directory so
upgrades can replace the executable without touching user data:

```sh
LOREFRAME_DB_PATH="$HOME/.local/share/loreframe/loreframe.db" ./loreframe
```

Open <http://127.0.0.1:8080/> or <http://127.0.0.1:8080/studio>. The SQLite
file contains works and uploaded/generated assets. Back it up before upgrades
using a SQLite-aware backup, or stop the process before copying its data
directory. The executable does not load a dotenv file. Pass model settings
(`LLM_BASE_URL`, `LLM_MODEL`, `LLM_API_KEY`) as environment variables or through
a protected service-manager environment file. They are not linked into the
binary. Omit the model settings to use offline mode. Explicit
`LOREFRAME_ASSET_CATALOG_PATH` and `LOREFRAME_WEB_DIR` override the embedded
defaults independently; leave both unset for a standalone installation.

The executable runs in the foreground. On a Linux server, let systemd own the
background process and restart policy rather than adding daemonization to the
executable. The app remains loopback-only and single-user; for private remote
access use an SSH tunnel rather than publishing the editor directly.

For local verification, run `make test` from a clean checkout and
`go test -tags loreframe_embed ./...` after building the frontend. Run the
release binary in an empty directory with a fresh SQLite path and check
`/healthz`, `/studio`, an index-referenced JavaScript file, and a bundled asset.
Restart with the same SQLite path to check persisted data.
