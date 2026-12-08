#!/usr/bin/env bash
set -euo pipefail

# Agente de referência para dispositivo remoto (ex.: celular Android com Termux + Tailscale).
# Captura segmentos MP4 localmente (store-and-forward) e envia para o camera-server via Tailscale.
# Nunca coloque tokens ou senhas RTSP diretamente neste arquivo; use variáveis de ambiente ou um .env local (0600).

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${ENV_FILE:-$SCRIPT_DIR/.env}"
if [[ -f "$ENV_FILE" ]]; then
  # shellcheck disable=SC1090
  source "$ENV_FILE"
fi

SERVER_URL="${SERVER_URL:-}"
CAMERA_ID="${CAMERA_ID:-}"
INGEST_TOKEN="${INGEST_TOKEN:-}"
SOURCE_RTSP="${SOURCE_RTSP:-}"
SOURCE_INPUT_ARGS="${SOURCE_INPUT_ARGS:-}"
QUEUE_DIR="${QUEUE_DIR:-$HOME/camera-queue}"
SEGMENT_SECONDS="${SEGMENT_SECONDS:-300}"
HEARTBEAT_INTERVAL="${HEARTBEAT_INTERVAL:-30}"
ENABLE_LIVE="${ENABLE_LIVE:-0}"
SOURCE_INFO="${SOURCE_INFO:-termux-ffmpeg}"
MIN_FILE_AGE_SEC="${MIN_FILE_AGE_SEC:-12}"

if [[ -z "$SERVER_URL" || -z "$CAMERA_ID" || -z "$INGEST_TOKEN" ]]; then
  echo "erro: defina SERVER_URL, CAMERA_ID e INGEST_TOKEN (no ambiente ou em $ENV_FILE)" >&2
  exit 1
fi
if [[ -z "$SOURCE_RTSP" && -z "$SOURCE_INPUT_ARGS" ]]; then
  echo "erro: defina SOURCE_RTSP ou SOURCE_INPUT_ARGS" >&2
  exit 1
fi

SERVER_URL="${SERVER_URL%/}"
mkdir -p "$QUEUE_DIR"

PIDS=()
cleanup() {
  trap - INT TERM EXIT
  for pid in "${PIDS[@]:-}"; do
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
    fi
  done
  wait 2>/dev/null || true
}
trap cleanup INT TERM EXIT

read_battery_pct() {
  if command -v termux-battery-status >/dev/null 2>&1; then
    local json pct
    json="$(termux-battery-status 2>/dev/null || true)"
    pct="$(printf '%s' "$json" | tr -d '\n' | sed -n 's/.*"percentage"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p')"
    if [[ -n "$pct" ]]; then
      printf '%s' "$pct"
    fi
  fi
}

count_queue() {
  find "$QUEUE_DIR" -maxdepth 1 -type f -name '*.mp4' 2>/dev/null | wc -l | tr -d ' '
}

record_loop() {
  while true; do
    local -a input_args=()
    if [[ -n "$SOURCE_INPUT_ARGS" ]]; then
      # shellcheck disable=SC2206
      input_args=($SOURCE_INPUT_ARGS)
    else
      input_args=(-rtsp_transport tcp -timeout 10000000 -i "$SOURCE_RTSP")
    fi

    ffmpeg -hide_banner -loglevel warning \
      "${input_args[@]}" \
      -c:v copy -c:a aac -b:a 32k \
      -avoid_negative_ts make_zero \
      -f segment \
      -segment_time "$SEGMENT_SECONDS" \
      -segment_format mp4 \
      -segment_atclocktime 1 \
      -reset_timestamps 1 \
      -strftime 1 \
      "$QUEUE_DIR/%Y-%m-%d_%H-%M-%S.mp4" || true

    sleep 3
  done
}

upload_loop() {
  while true; do
    local now file mtime age name code
    now="$(date +%s)"
    while IFS= read -r file; do
      [[ -f "$file" ]] || continue
      mtime="$(stat -c %Y "$file" 2>/dev/null || stat -f %m "$file" 2>/dev/null || echo "$now")"
      age=$((now - mtime))
      if (( age < MIN_FILE_AGE_SEC )); then
        continue
      fi
      name="$(basename "$file")"
      code="$(curl -sS -o /dev/null -w '%{http_code}' \
        -X POST \
        -H "Authorization: Bearer $INGEST_TOKEN" \
        --data-binary "@$file" \
        "$SERVER_URL/api/ingest/$CAMERA_ID/segment?filename=$name" || echo "000")"
      if [[ "$code" == "200" || "$code" == "201" ]]; then
        rm -f "$file"
        echo "[upload] enviado ($code): $name"
      else
        echo "[upload] falha temporária ($code) para $name; mantido na fila" >&2
        break
      fi
    done < <(find "$QUEUE_DIR" -maxdepth 1 -type f -name '*.mp4' | sort)

    sleep 5
  done
}

heartbeat_loop() {
  while true; do
    local q bat payload
    q="$(count_queue)"
    bat="$(read_battery_pct)"
    if [[ -n "$bat" ]]; then
      payload="$(printf '{"queue_depth":%s,"battery_pct":%s,"source_info":"%s"}' "$q" "$bat" "$SOURCE_INFO")"
    else
      payload="$(printf '{"queue_depth":%s,"source_info":"%s"}' "$q" "$SOURCE_INFO")"
    fi

    curl -sS -o /dev/null \
      -X POST \
      -H "Authorization: Bearer $INGEST_TOKEN" \
      -H "Content-Type: application/json" \
      -d "$payload" \
      "$SERVER_URL/api/ingest/$CAMERA_ID/heartbeat" || true

    sleep "$HEARTBEAT_INTERVAL"
  done
}

live_push_loop() {
  while true; do
    local -a input_args=()
    if [[ -n "$SOURCE_INPUT_ARGS" ]]; then
      # shellcheck disable=SC2206
      input_args=($SOURCE_INPUT_ARGS)
    else
      input_args=(-rtsp_transport tcp -timeout 10000000 -i "$SOURCE_RTSP")
    fi

    ffmpeg -hide_banner -loglevel warning \
      "${input_args[@]}" \
      -vf "scale=-2:480,fps=6" \
      -q:v 6 \
      -f mpjpeg -boundary_tag ffmpeg \
      pipe:1 \
      | curl -sS -o /dev/null \
          -X POST \
          -H "Authorization: Bearer $INGEST_TOKEN" \
          -H "Content-Type: multipart/x-mixed-replace; boundary=ffmpeg" \
          --data-binary @- \
          "$SERVER_URL/api/ingest/$CAMERA_ID/live" || true

    sleep 5
  done
}

echo "[push-agent] iniciando para câmera '$CAMERA_ID' -> $SERVER_URL (fila: $QUEUE_DIR)"
record_loop &
PIDS+=("$!")
upload_loop &
PIDS+=("$!")
heartbeat_loop &
PIDS+=("$!")

if [[ "$ENABLE_LIVE" == "1" ]]; then
  live_push_loop &
  PIDS+=("$!")
fi

wait
