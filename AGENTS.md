# Muster: notes for coding agents

Muster is a single-pane management system for Jared's homelab: one posture number (the weighted share of assets inside their fix windows), the suspense of every finding, update history with rollback, backups and snapshots, and a fixed catalog of actions, on the web and in an Android app that keeps control off-network.

**Status:** milestones 1, 1b, 1c and 4 are built; 5 (Console) is designed (see the milestone table in `docs/DESIGN.md` section 2). The screens live on the design canvas: https://claude.ai/artifact/J1ZjzqiQrF5w4Bcd3dq5W1

Go 1.26.9 (`GOTOOLCHAIN=go1.26.9` fetches it). Run `go vet ./... && go test ./...` before every push. To look at the UI with sample data: `SEED_DIR=/tmp/mstate go test -run TestSeedDemo .`, then `MUSTER_STATE=/tmp/mstate MUSTER_ADDR=127.0.0.1:39417 go run .` and sign in as `jared` / `correct horse battery`.

The Android app is in `android/` (Gradle, JDK 21, Android SDK platform 37.2). `./gradlew :shared:jvmTest :app:recordRoborazziDebug :app:lintDebug :app:assembleDebug` runs everything CI runs; the tests build and start the Go server themselves. The tethersys library comes from `android/tether/build.sh` (Rust, cargo-ndk, the NDK); without it the app builds and simply can't use Reach from anywhere.

## Read before changing anything

- `docs/DESIGN.md`: intent, architecture, data model, collectors, the scoring model, actions, rollback, backups, remote access, deployment. Read it whole before writing code.
- `docs/UI.md`: the visual system. Read it before touching any screen, web or app.
- Burrow (`github.com/xattribution/burrow`, `docs/DESIGN.md` sections 14, 16 and 16c): the device channel, pairing, the tethersys bridge and the installer that Muster reuses. Copy that code rather than rewriting it.

## Rules

- Push straight to `main`. One branch, no pull requests.
- American spelling in code, comments, copy and docs.
- Posture changes only when a window ends or a fix lands. Anything that makes it move on drift, alerts or a machine switching off is a bug (DESIGN.md section 6).
- Actions come only from the catalog, with a safety net first and a health check after (DESIGN.md section 8).
- Each color has one meaning and every color is a token (UI.md section 2).
- Muster ships as one container. Tailscale is built in with tsnet and set up in the UI; never add a sidecar container.
- Keep `install.sh` and `compose.yaml` working together: check with `bash -n install.sh`, `shellcheck install.sh` and `docker compose config`.
- When behavior changes, update DESIGN.md or UI.md in the same commit.
- Every operation is a tool in `ops.go`, which the web UI's actions should match and which serves the REST API, MCP and `muster call` (DESIGN.md section 5b). Add new operations there, never as a one-off endpoint. No tool may return a secret.
