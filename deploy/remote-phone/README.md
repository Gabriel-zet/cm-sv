# Dispositivo Remoto (Telefone Velho + Tailscale)

Este guia descreve os dois fluxos suportados pelo `camera-server` para receber imagens de câmeras externas via Tailscale:

- **Opção A (Nativa `push_ingest` — recomendada para gravação resiliente):** um celular Android velho com Termux + `ffmpeg` + `curl` envia segmentos MP4 em fila local (*store-and-forward*), heartbeat e live opcional para `/api/ingest/{id}/*`.
- **Opção B (Apps prontos de streaming — `rtsp_pull`):** um aplicativo como **Larix Broadcaster** ou **IP Webcam** transmite RTMP/SRT/RTSP para um relay opcional (ex.: MediaMTX no notebook), que o `camera-server` consome como câmera `rtsp_pull`.

---

## Opção A — Ponte nativa `push_ingest` (Termux + FFmpeg + Tailscale)

### 1. Gerar o token e o hash no notebook

Na raiz do projeto compilado:

```bash
./hashgen -token
```

Guarde o `token` (usado apenas no celular) e coloque o `ingest_token_hash` (`sha256$...`) no `configs/config.json` do notebook:

```json
{
  "id": "camera-externa-01",
  "name": "Local Externo",
  "enabled": true,
  "mode": "push_ingest",
  "ingest_token_hash": "sha256$SEU_HASH_AQUI",
  "quota_pct": 30,
  "max_segment_mb": 256,
  "offline_after_seconds": 90
}
```

### 2. Preparar o celular Android

1. Instale o **Tailscale** no celular e conecte na mesma Tailnet do notebook (desative otimização de bateria para o Tailscale e para o Termux).
2. Instale o **Termux** (F-Droid ou GitHub) e opcionalmente **Termux:API** (para telemetria de bateria):

```bash
pkg update && pkg upgrade -y
pkg install -y ffmpeg curl
```

### 3. Configurar e executar o `push-agent.sh`

Copie [push-agent.sh](push-agent.sh) para o Termux e crie um arquivo `.env` local com permissão restrita (`chmod 600 .env` — **nunca** versione esse arquivo):

```bash
cat << 'EOF' > .env
SERVER_URL="https://SEU-NOTEBOOK.SUA-TAILNET.ts.net"
CAMERA_ID="camera-externa-01"
INGEST_TOKEN="COLE_O_TOKEN_GERADO_AQUI"
SOURCE_RTSP="rtsp://usuario:senha@IP_DA_CAMERA_REMOTA:554/stream"
SEGMENT_SECONDS=300
ENABLE_LIVE=0
EOF
chmod 600 .env
chmod +x push-agent.sh
./push-agent.sh
```

- **Se a internet cair:** os blocos `.mp4` permanecem em `~/camera-queue` e são enviados em ordem assim que a conexão Tailscale voltar (o servidor garante idempotência se houver reenvio).
- **Para habilitar transmissão ao vivo push:** defina `ENABLE_LIVE=1` no `.env`.
- **Usando a própria câmera do celular (sem câmera IP externa):** substitua `SOURCE_RTSP` por `SOURCE_INPUT_ARGS` apontando para a fonte de vídeo disponível no dispositivo (ex.: fluxo local de câmera Android/IP Webcam).

---

## Opção B — Apps prontos (Larix Broadcaster / RTSP direto) via `rtsp_pull`

Se preferir usar um aplicativo pronto de câmera no celular:

1. No notebook, receba o stream SRT/RTMP do celular pela Tailnet usando um relay leve como o **MediaMTX** (expondo localmente em `rtsp://127.0.0.1:8554/celular-externo`).
2. Cadastre no `configs/config.json` uma câmera com `"mode": "rtsp_pull"` apontando para `rtsp://127.0.0.1:8554/celular-externo`.
3. O `camera-server` gravará, indexará, aplicará cotas e servirá MJPEG/HLS normalmente como qualquer câmera RTSP.
