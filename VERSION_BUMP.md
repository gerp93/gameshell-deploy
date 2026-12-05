# Version bump

Auto Release (`.github/workflows/auto-release.yml`) always does at least a
patch bump on every push to `main` — it doesn't care what changed. So to
force a release with no real code change (e.g. to pick up an updated
KVG_Standards reusable workflow), edit this file instead of pushing an
empty commit. Add a one-line entry below with the date and why, so the
commit shows a real diff instead of nothing.

- 2026-08-07 — created this file
- 2026-11-30 — added the headless web front end and its linux/amd64 release asset (release-web.yml); the web binary is built by the release itself, no manual bump needed
- 2026-12-01 — Cut Release gained an optional `platforms` input (default `windows,linux,macos`, passed to KVG_Standards' release-go-gui.yml) so a release can be cut without macOS when the macOS runner is stuck; Auto Release is unchanged and still builds all three
- 2026-12-01 — release-web.yml can be run on its own (`workflow_dispatch`, input `version`) to attach the web assets to an existing release, and the `web` job in Auto Release / Cut Release no longer skips when a desktop platform (e.g. macOS) is cancelled — v0.1.41 shipped without its web assets that way
