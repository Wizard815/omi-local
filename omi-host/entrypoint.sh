#!/usr/bin/env bash
# Entrypoint for the Omi local host container.
# Starts: redis (6380), firebase firestore+auth emulators (8085, auth 9099 on loopback),
#         the CalDAV server (Radicale, 5232; caldav-env.sh), backend (8000).
# Provider mode: "offline" = no external keys (STT/LLM calls are inert);
#                "real" = uses OPENAI_API_KEY / DEEPGRAM_API_KEY from environment.
set -uo pipefail
cd /app

STATE=/data
mkdir -p "$STATE/logs" "$STATE/redis" "$STATE/firebase-export"
export PATH="/app/backend/.venv/bin:$PATH"

# ---- Local only ----
# Every Python process below loads omi-host/egress-guard/sitecustomize.py: it
# refuses (block) or reports (log) any connection that isn't loopback or the LAN,
# and writes each attempt to $STATE/logs/egress.jsonl. OMI_EGRESS_ALLOW opens a
# destination on purpose (e.g. api.openai.com when you add your own key).
# The network rules in omi-host/NETWORK.md cover what Python can't see.
export OMI_EGRESS_GUARD="${OMI_EGRESS_GUARD:-block}"
export OMI_EGRESS_LOG="${OMI_EGRESS_LOG:-$STATE/logs/egress.jsonl}"
export PYTHONPATH="/app/omi-host/egress-guard${PYTHONPATH:+:$PYTHONPATH}"
# Libraries that phone home or fetch models/vocabularies on their own.
export TIKTOKEN_CACHE_DIR="${TIKTOKEN_CACHE_DIR:-/app/tiktoken-cache}"   # baked into the image
export HF_HUB_OFFLINE=1 TRANSFORMERS_OFFLINE=1 HF_HUB_DISABLE_TELEMETRY=1
export LANGCHAIN_TRACING_V2=false LANGSMITH_TRACING=false
# No third-party tracing or analytics, even if a key was copied into .env: the
# backend has no PostHog any more and ignores LangSmith when self-hosted.
unset LANGSMITH_API_KEY LANGCHAIN_API_KEY LANGSMITH_ENDPOINT LANGCHAIN_ENDPOINT
export ANONYMIZED_TELEMETRY=False DO_NOT_TRACK=1
export NO_UPDATE_NOTIFIER=1                                              # firebase-tools' npm update check
# google-auth probes the GCE metadata server when it finds no credentials.
export GCE_METADATA_HOST=127.0.0.1:9 GCE_METADATA_IP=127.0.0.1:9
# Screen-activity search embeds with Gemini unless told not to.
export SCREEN_ACTIVITY_VECTORS_DISABLED_UIDS="${SCREEN_ACTIVITY_VECTORS_DISABLED_UIDS:-*}"

echo "=== Omi local host container ==="
echo "provider mode: ${PROVIDER_MODE:-offline}"

# ---- ENCRYPTION_SECRET ----
# A private key per install, kept on the data volume; a volume already written
# under the old published default keeps it (encryption-env.sh). Sourced before
# Redis and Firestore start, while a new volume is still empty.
. /app/omi-host/encryption-env.sh

# ---- Redis ----
# AOF persistence, pointed at the already-mounted /data volume: the
# dashboard's model picker (and other runtime settings) live only in Redis,
# no Firestore backing. --save "" --appendonly no discarded all of that on
# every restart — same class of bug as the Firebase emulator's lost
# export-on-exit below, just silent since there's no login error to notice
# it by, only a stale/empty model selection routing nowhere.
redis-server --bind 0.0.0.0 --port 6380 --dir "$STATE/redis" --appendonly yes --appendfsync everysec \
  > "$STATE/logs/redis.log" 2>&1 &
REDIS_PID=$!
echo "redis: pid $REDIS_PID"

# ---- Firebase emulators (firestore + auth) ----
# firebase.json binds emulators to 127.0.0.1 — fine bare-metal, but inside this
# container the published :8085 port DNATs to the container's eth0, not its
# loopback, so the container-local config below rebinds Firestore to 0.0.0.0.
# The auth emulator stays on loopback: only this backend and the seed script
# talk to it. Its tokens are unsigned, and phones sign in through
# /v1/auth/local-login instead (see auth-env.sh).
#
# Also adds a "ui" block here rather than in the shared repo-root firebase.json
# (which scripts/dev-harness and others also read) — the Emulator UI (Firestore
# data browser) was never actually enabled, so the dashboard's "Firestore
# Emulator UI" link has never worked. It binds to 0.0.0.0:4000 like the other
# emulators, but that port is deliberately NOT published in docker-compose.yml —
# it has no auth of its own, so it's only reachable via the optional
# firestore-ui-proxy sidecar (HTTP Basic Auth, FIRESTORE_UI_ENABLED=1).
python - <<'PY'
import json
cfg = json.load(open('/app/firebase.json'))
for name, emu in cfg.get('emulators', {}).items():
    emu['host'] = '127.0.0.1' if name == 'auth' else '0.0.0.0'
cfg.setdefault('emulators', {})['ui'] = {'enabled': True, 'host': '0.0.0.0', 'port': 4000}
json.dump(cfg, open('/app/firebase.docker.json', 'w'), indent=2)
PY
# The Firestore emulator is a separate JVM subprocess the Node CLI supervises
# -- its own crash/GC/stack-trace output goes to firestore-debug.log in the
# CLI's cwd (/app, the image's writable layer), not through the CLI's stdout
# above. That means it's lost every time this container is recreated, which
# is exactly when you'd want it most: if the JVM died and silently came back
# empty mid-session (no connection-refused, no restart, just empty
# collections), the container recreation that "fixes" it also destroys the
# only evidence of why. Symlink it into the persisted volume so it survives.
mkdir -p "$STATE/logs"
# Rotate rather than truncate: if this start follows exactly the kind of
# silent mid-session data loss this is here to catch, the previous run's log
# is the only evidence -- overwriting it on the "fix" (a restart) would
# destroy it. Keep one prior copy.
if [ -f "$STATE/logs/firestore-debug.log" ]; then
  mv "$STATE/logs/firestore-debug.log" "$STATE/logs/firestore-debug.log.previous"
fi
: > "$STATE/logs/firestore-debug.log"
ln -sf "$STATE/logs/firestore-debug.log" /app/firestore-debug.log

# The Firestore emulator is a JVM holding the whole dataset; left alone it
# may claim a quarter of the host's RAM. OMI_FIRESTORE_HEAP bounds it.
JAVA_TOOL_OPTIONS="-Xmx${OMI_FIRESTORE_HEAP:-2g} ${JAVA_TOOL_OPTIONS:-}" \
firebase emulators:start --config /app/firebase.docker.json --only firestore,auth,ui --project demo-omi-local \
  --import "$STATE/firebase-export" --export-on-exit "$STATE/firebase-export" \
  > "$STATE/logs/firebase-emulators.log" 2>&1 &
FIREBASE_PID=$!
echo "firebase emulators: pid $FIREBASE_PID"

# --export-on-exit only fires on the emulator's own graceful shutdown. This
# script used to `exec` straight into uvicorn, which replaces PID 1 and
# permanently severs any chance of forwarding Docker's stop signal to this
# backgrounded emulator — every `docker stop`/`restart` silently lost all
# local accounts. Stay PID 1 and forward the signal instead, sequentially:
# wait for the export to fully finish before touching anything else, so a
# slow flush can't race a simultaneous kill of the backend/redis. SIGINT
# (not TERM) for firebase specifically — the Node CLI is built and tested
# against Ctrl-C far more than SIGTERM, and empirically this is what
# actually triggers the export reliably.
#
# The same path runs when the backend itself dies (see the end of this
# file): the emulator still exports, and the container exits non-zero so
# Docker's restart policy brings it back. Between those, maintenance.sh
# exports on a timer, so a crash that never reaches here loses minutes.
finish() {
  local code="${1:-0}"
  [ -n "${MAINTENANCE_PID:-}" ] && kill -TERM "$MAINTENANCE_PID" 2>/dev/null
  echo "shutting down: signaling firebase emulators (pid $FIREBASE_PID) to export..."
  kill -INT "$FIREBASE_PID" 2>/dev/null
  wait "$FIREBASE_PID" 2>/dev/null
  echo "firebase emulators exited, export complete"
  [ -n "${BACKEND_PID:-}" ] && kill -TERM "$BACKEND_PID" 2>/dev/null
  kill -TERM "$REDIS_PID" 2>/dev/null
  [ -n "${LLM_ADAPTER_PID:-}" ] && kill -TERM "$LLM_ADAPTER_PID" 2>/dev/null
  [ -n "${RADICALE_PID:-}" ] && kill -TERM "$RADICALE_PID" 2>/dev/null
  exit "$code"
}
trap 'finish 0' TERM INT

# wait for auth emulator
for i in $(seq 1 90); do
  if (exec 3<>/dev/tcp/127.0.0.1/9099) 2>/dev/null; then exec 3>&-; break; fi
  sleep 1
done
echo "auth emulator ready"

# Timed exports and backups of the data volume (see maintenance.sh).
. /app/omi-host/maintenance.sh
omi_maintenance_loop &
MAINTENANCE_PID=$!

# ---- Backend ----
cd /app/backend
# Stage mapping mirrors scripts/dev-harness (config.py): offline -> "offline",
# anything else -> "local" (emulator harness). "real" is NOT a valid stage.
if [ "${PROVIDER_MODE:-offline}" = "offline" ]; then
  export OMI_ENV_STAGE=offline
else
  export OMI_ENV_STAGE=local
fi
export FIRESTORE_EMULATOR_HOST=127.0.0.1:8085
export FIREBASE_AUTH_EMULATOR_HOST=127.0.0.1:9099
# The emulator is this stack's real auth store, so keep upstream's password-less
# local-dev token route (routers/auth.py) switched off.
export OMI_DISABLE_LOCAL_DEV_TOKEN_ROUTE=1
export FIREBASE_AUTH_PROJECT_ID=demo-omi-local
export FIREBASE_PROJECT_ID=demo-omi-local
# The emulator's special default database is the literal sentinel "(default)",
# not a database named "default" -- those are two different databases in
# Firestore's multi-database model. The emulator auto-provisions a "default"-
# named one on first write with no complaint, so reads/writes worked fine all
# along; but `firebase emulators:export`/`--import` only ever serializes
# "(default)", which stayed permanently empty. Every restart "worked" (clean
# shutdown, clean re-import, no errors) while silently re-importing nothing,
# because the emulator was always exporting the wrong (perpetually-empty)
# database. Confirmed directly: querying database="default" during a live
# session showed real documents; querying "(default)" at the same moment
# showed zero.
export FIRESTORE_DATABASE_ID="(default)"
export FIREBASE_API_KEY="${FIREBASE_API_KEY:-local-firebase-auth-emulator-api-key}"
# Upstream's single memory switch (backend/config/memory_rollout.py). Unset reads
# as off, which pauses every memory write; MEMORY_MODE and
# MEMORY_CANONICAL_CONSOLIDATION_ENABLED are retired upstream.
export MEMORY_ENABLED="${MEMORY_ENABLED:-on}"
export REDIS_DB_HOST=127.0.0.1 REDIS_DB_PORT=6380 REDIS_DB_PASSWORD=
export ENVIRONMENT=local-dev-harness
# The backend treats "Bearer <ADMIN_KEY><uid>" as that user. A fixed default
# (this used to be "local-dev-admin-key-", published in this repo) is a skeleton
# key for anyone who can reach the backend, e.g. through a Cloudflare tunnel.
# Generate one per start unless the operator pins their own; in-container
# scripts read it from the backend process (scripts/_container_env.py).
export ADMIN_KEY="${ADMIN_KEY:-$(python3 -c 'import secrets; print(secrets.token_urlsafe(32))')}"
# Typesense intentionally unconfigured (conversation full-text search is optional;
# the client falls back to Firestore queries). Leave unset.
export BASE_API_URL="${BASE_API_URL:-http://127.0.0.1:8000}"
export API_BASE_URL="${BASE_API_URL}"
export OMI_LLM_GATEWAY_FEATURE_MODE=off
# Upstream writes conversation notes only through the shaped notes agent and
# fails closed ("Shaped notes disabled") unless this is on; its prod runtime
# overlay sets it, so a self-hosted stack has to set it here.
export OMI_SHAPED_AGENT_MODE="${OMI_SHAPED_AGENT_MODE:-on}"
# Upstream fires the hourly daily-summary/notification job from Cloud Scheduler;
# here the backend runs it in-process (utils/other/local_scheduler.py).
export OMI_LOCAL_SCHEDULER="${OMI_LOCAL_SCHEDULER:-1}"
# The backend's self-hosting switch (backend/utils/self_hosting.py): no billing
# plane, no account cutover, no Cloud Tasks queue, no cloud STT without keys.
export OMI_SELF_HOSTED=1
export PORT=8000 PYTHONUNBUFFERED=1

# ---- Merge proxy, inside this container ----
# OMI_MERGE_PROXY=inside (the compose default) runs merge_proxy.py here instead
# of a separate omi-proxy container: one model list from every UPSTREAMS
# backend (Argos by default), on port 4100 (4000 is the emulator UI); like the
# llm-adapter, other containers on its networks reach it as omi-local:4100.
# It is started again if it stops.
if [ "${OMI_MERGE_PROXY:-}" = "inside" ]; then
  MERGE_PORT="${MERGE_PORT:-4100}"
  ( export MERGE_PORT REDIS_DB_HOST=127.0.0.1 REDIS_DB_PORT=6380
    cd /app/omi-host && while true; do
      uvicorn merge_proxy:app --host 0.0.0.0 --port "$MERGE_PORT" >> "$STATE/logs/merge-proxy.log" 2>&1
      echo "merge proxy stopped; starting it again in 5 s" >> "$STATE/logs/merge-proxy.log"; sleep 5
    done ) &
  MERGE_PROXY_PID=$!
  export OPENAI_BASE_URL="http://127.0.0.1:${MERGE_PORT}/v1"
  export OMI_MERGE_PROXY_URL="http://127.0.0.1:${MERGE_PORT}"
  echo "merge proxy: pid $MERGE_PROXY_PID (OpenAI API on :${MERGE_PORT})"
fi

# Optional: route chat/LLM calls to a local OpenAI-compatible server
# (e.g. llama.cpp --port 8081 on the MI50s). Model names (gpt-5.6-luna, gpt-5-nano)
# can be aliased with llama.cpp's --alias / -cv options or an OpenAI-compatible proxy.
if [ -n "${OPENAI_BASE_URL:-}" ]; then
  export OPENAI_BASE_URL
  echo "LLM routed to OPENAI_BASE_URL=$OPENAI_BASE_URL"
  # Anthropic->OpenAI adapter: the main agentic chat uses the Anthropic SDK
  # (claude-sonnet-4-6). The adapter translates the Messages API (streaming +
  # tool calls) to the OpenAI-compatible server, so that path is local too.
  # The backend's anthropic SDK picks up ANTHROPIC_BASE_URL from the env.
  python /app/omi-host/local_llm_adapter.py > "$STATE/logs/llm-adapter.log" 2>&1 &
  LLM_ADAPTER_PID=$!
  echo "llm-adapter: pid $LLM_ADAPTER_PID (Anthropic API on :${LLM_ADAPTER_PORT:-8788})"
  export ANTHROPIC_BASE_URL="http://127.0.0.1:${LLM_ADAPTER_PORT:-8788}"
  export ANTHROPIC_API_KEY="omi-local-llm-adapter-no-auth"
fi

# Public URL for the dashboard
export PUBLIC_URL="${PUBLIC_URL:-http://0.0.0.0:8000}"

if [ "${PROVIDER_MODE:-offline}" = "offline" ]; then
  export OPENAI_API_KEY="${OPENAI_API_KEY:-sk-omi-local-harness-offline-openai-not-real}"
  # No placeholder Gemini key: with none set, the backend takes its local paths
  # (embeddings through OPENAI_BASE_URL) instead of calling Google with a fake key.
  export ANTHROPIC_API_KEY="${ANTHROPIC_API_KEY:-omi-local-harness-offline-anthropic-not-real}"
  # Audio stays fully local unless you add cloud STT keys or move it with
  # OMI_AUDIO_URL: audio-env.sh, sourced below, does the routing.
  echo "NOTE: offline mode — no cloud AI keys. LLM via OPENAI_BASE_URL (llama.cpp)."
fi

# Where audio goes (bundled omi-audio by default) and the live-STT chain.
. /app/omi-host/audio-env.sh

# The key that signs login sessions (generated once, kept on the volume).
. /app/omi-host/auth-env.sh

# The stack's CalDAV server (tasks and calendar) and the backend's default
# account on it; the password is generated once and kept on the volume.
. /app/omi-host/caldav-env.sh
omi_caldav_start

echo "backend: starting"
uvicorn main:app --host 0.0.0.0 --port 8000 &
BACKEND_PID=$!
wait "$BACKEND_PID"
BACKEND_STATUS=$?
# A stop signal lands in the trap above and never returns here. Reaching this
# line means the backend died on its own: export, then let Docker restart us.
echo "backend exited on its own (status $BACKEND_STATUS); exporting before restart" >&2
finish 1
