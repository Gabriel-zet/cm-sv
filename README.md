# Camera Server — DVR/NVR residencial em Go

Sistema de gravação contínua para câmera IP RTSP (testado com câmeras ICSee),
rodando 24/7 em notebook antigo com Debian headless.

## Como funciona

- `internal/recorder`: controla o processo do FFmpeg, grava em segmentos de
  10 minutos (`stream copy` no vídeo, sem reencodar; áudio convertido para AAC),
  detecta quedas e reinicia automaticamente com backoff exponencial.
- `internal/storage`: indexa os arquivos gravados no SQLite e aplica a
  política de limpeza (quando o disco passa de `max_usage`%, apaga os vídeos
  mais antigos até voltar para `target_low`%).
- `internal/database`: metadados dos vídeos em SQLite (`github.com/mattn/go-sqlite3`, cgo).
- `internal/api`: API REST + servidor de arquivos estáticos do frontend.
- `internal/auth`: login com sessão via cookie; senha com hash PBKDF2-HMAC-SHA256
  (implementado só com a stdlib, sem dependências externas de criptografia).
- `internal/monitor`: checagem simples de conectividade TCP com a câmera.
- `web/frontend`: interface web responsiva em React/TypeScript, compilada pelo
  Vite para `web/frontend/dist`, com dashboard, lista de gravações, player e
  visualização ao vivo via HLS.

## Requisitos no servidor (o notebook)

```bash
sudo apt-get install -y ffmpeg gcc golang-go   # golang-go só é necessário para compilar
```

O binário final não precisa do Go instalado, apenas do `ffmpeg` e das libs
padrão do sistema (o driver SQLite usa cgo, então é preciso ter `libc`/`gcc`
disponíveis na hora de compilar, mas não em tempo de execução).

Node.js e npm são necessários somente para compilar o frontend React. O
servidor Go em produção não precisa do Node.js: ele serve os arquivos já
gerados em `web/frontend/dist`.

## Build

Compile o frontend antes de compilar e executar o servidor Go:

```bash
cd camera-server
cd web/frontend && npm ci && npm run build
cd ../..
```

O comando gera `web/frontend/dist`, que deve existir ao iniciar o servidor.
Depois compile o backend:

```bash
export GOPROXY=direct GOSUMDB=off   # necessário só se o proxy padrão do Go não for acessível
go mod tidy
CGO_ENABLED=1 go build -o camera-server ./cmd/server
go build -o hashgen ./cmd/hashgen
```

## Configuração

1. Gere o hash da senha de login:
   ```bash
   ./hashgen "sua-senha-aqui"
   # pbkdf2$100000$<salt>$<hash>
   ```
2. Copie `configs/config.json` e preencha:
   - `camera.rtsp`: sua URL RTSP real (`rtsp://usuario:senha@IP:554`)
   - `storage.path`: onde gravar (ex: `/srv/camera`, idealmente no SSD)
   - `auth.username` / `auth.password_hash`: saída do passo 1

## Rodando manualmente

```bash
./camera-server -config configs/config.json
```

A interface fica em `http://IP_DO_NOTEBOOK:8080` dentro da rede local.

## Rodando como serviço (systemd)

Gere o frontend com `(cd web/frontend && npm ci && npm run build)` antes de
copiar os arquivos de implantação. O conteúdo de `web/frontend/dist` não é
versionado no Git e precisa ser incluído no pacote de deploying.

```bash
sudo useradd -r -s /usr/sbin/nologin camera
sudo mkdir -p /opt/camera-server /srv/camera /opt/camera-server/web/frontend/dist
sudo cp -r camera-server configs /opt/camera-server/
sudo cp -r web/frontend/dist/. /opt/camera-server/web/frontend/dist/
sudo chown -R camera:camera /opt/camera-server /srv/camera

sudo cp deploy/camera-server.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now camera-server
sudo systemctl status camera-server
journalctl -u camera-server -f
```

> Ajuste `ReadWritePaths` no `.service` se o `storage.path` do seu
> `config.json` for diferente de `/srv/camera`.

## Endpoints da API

Todos exceto `/api/login` exigem cookie de sessão (login prévio).

| Método | Rota | Descrição |
|---|---|---|
| POST | `/api/login` | `{"username","password"}` → seta cookie de sessão |
| POST | `/api/logout` | encerra a sessão |
| GET | `/api/status` | status da câmera, gravação, disco, última gravação |
| GET | `/api/videos` | lista gravações (`?limit=&offset=`) |
| GET | `/api/videos/{id}` | detalhes de uma gravação |
| DELETE | `/api/videos/{id}` | exclui gravação manualmente |
| GET | `/stream/{filename}` | reproduz/baixa o arquivo MP4 |
| GET | `/camera/live.m3u8` | playlist HLS ao vivo (inicia ffmpeg sob demanda) |

## Acesso remoto

O app só expõe a interface na rede local por padrão (sem TLS/expor a internet).
Para acesso fora de casa, recomenda-se **Tailscale** ou uma **VPN WireGuard**
apontando para a porta configurada (`server.port`), em vez de abrir a porta
no roteador.

## Extensões futuras (arquitetura já preparada para isso)

- múltiplas câmeras: hoje `config.camera` é um único objeto; para várias
  câmeras, troque por uma lista e instancie um `recorder.Recorder` +
  `recorder.LiveHLS` por câmera, com subpastas próprias em `storage.path`.
- detecção de movimento / reconhecimento de pessoas: pode entrar como um
  novo pacote `internal/vision` consumindo frames do stream RTSP (ex. via
  `ffmpeg -f image2pipe` periodicamente) sem tocar no pipeline de gravação.
- notificações no celular: um pacote `internal/notify` disparado pelo
  `vision` ou por eventos de `recorder` (câmera offline, disco cheio etc.).

## Limitações conhecidas / pontos de atenção

- O driver SQLite usado (`mattn/go-sqlite3`) depende de cgo — funciona bem
  no Debian normal, mas exige `gcc` disponível durante a compilação.
- A verificação de câmera online é só um `TCP dial` na porta RTSP; não abre
  um segundo stream para não competir com a gravação (a maioria das câmeras
  ICSee tem limite baixo de conexões simultâneas).
- O HLS ao vivo reencoda apenas o áudio (vídeo é `copy`), mas ainda assim
  consome CPU no notebook enquanto houver alguém assistindo — por isso ele
  se desliga sozinho após 30s sem acesso.
