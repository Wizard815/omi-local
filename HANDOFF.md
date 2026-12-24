# Handoff: omi-local

For any model or person picking this repo up without the earlier chats. Written 2026-12-24. Code and docs in this repo win over this page when they differ.

The house's own Omi: a server and an Android app for the Omi pendant.

## Read first
- `AGENTS.md`: layout and rules.
- `docs/design.md`, `docs/setup.md`, `docs/api.md`, `docs/android.md`.
- Handoff share: `memory/omi.md`.

## Where things stand
- The new Omi is on `main` and live. The old fork still runs only so old data can be read.
- PR 3 (`fix/ci-58155c0-all`) repairs CI. Open.

## Next steps
- Review and merge PR 3.
- Rotate Omi's ALLGlance key (Wizard).

## Build and check
- Server: `go test ./...`. App: `./gradlew testDebugUnitTest` in its folder. `demo/eval` checks answers with a real model.

## Don't
- Don't change the app's signing key.
- Don't flash other firmware on the pendant. It stays stock.
- Don't put addresses, hostnames, logins, people's names or keys in this repo. Secrets live in environment files on the servers; docs name the variable only.
- Don't deploy, restart or change live settings without Wizard's OK. Tag the running image first so there is a way back.

## The rest of the notes
The full handoff (all systems, live paths, per-topic notes, project memory) is on the homelab NAS share: `HomeLab/handoff/START-HERE.md`. It isn't in this repo because it holds private details.
