# Camera Server — Refatorado

DVR/NVR residencial para câmera IP RTSP, executado continuamente em um
notebook Debian. O projeto foi refatorado com uma interface React responsiva,
mantendo o backend Go e o pipeline de gravação existentes.

## Estado do projeto

### Frontend refatorado

O frontend fica em `web/frontend` e usa:

- React + TypeScript;
- Vite;
- Tailwind/shadcn Base UI;
- tema escuro responsivo;
- animações discretas com suporte a `prefers-reduced-motion`.

Funcionalidades disponíveis:

- login e logout com sessão por cookie;
- dashboard com câmera, gravação, disco, memória e CPU;
- Wake-on-LAN;
- visualização ao vivo multi-câmera (MJPEG e HLS conforme suporte da câmera);
- lista, filtro por câmera, reprodução, download e exclusão de gravações;
- aba **Câmeras** para gerenciar ativação, nome, cotas garantidas de disco e limites globais de retenção (persistidos em SQLite);
- player responsivo com enquadramento dual-lens (`8:9` completo, topo `16:9` e base `16:9`);
- suporte a instalação como PWA (`standalone`) com pausa automática do stream em segundo plano;
- retorno automático ao login quando a sessão expira.

### Visualização ao vivo

O stream bruto atual tem resolução vertical `2304×2592`. Por isso, o frontend
usa um viewport responsivo em proporção aproximada `8:9`, evitando forçar a
imagem em `16:9` e cortar conteúdo em telas pequenas.

Há dois modos disponíveis:

- **MJPEG:** padrão, compatível com a maioria dos navegadores;
- **HLS:** usa reprodução nativa quando suportada pelo navegador.

O backend mantém os dois endpoints. O MJPEG é preferido em navegadores sem
suporte nativo a HLS.

## Backend atual

O backend continua implementado em Go:

- `internal/camera`: gerencia múltiplas câmeras (`rtsp_pull` e base `push_ingest`), ciclo de vida e configurações persistidas em SQLite;
- `internal/recorder`: supervisiona o FFmpeg (gravação segmentada, HLS fMP4 e hub MJPEG compartilhado) com redação RTSP nos logs;
- `internal/storage`: indexa gravações por câmera no SQLite, aplica política de retenção respeitando cotas garantidas por câmera e reconcilia arquivos ausentes;
- `internal/database`: persiste metadados das gravações (`videos`) e parâmetros editáveis (`camera_settings` e `storage_settings`);
- `internal/logrotate`: rotação automática dos logs de FFmpeg;
- `internal/api`: API REST, streams multi-câmera e servidor dos assets compilados do frontend;
- `internal/auth`: autenticação por cookie (flag `Secure` dinâmica para HTTPS) e senha com PBKDF2-HMAC-SHA256;
- `internal/monitor`: verifica a conectividade TCP da câmera e lê uso de CPU/memória.

O backend serve `web/frontend/dist` diretamente. Node.js e npm são necessários
somente durante o build; não são necessários em runtime.

## Requisitos de build

No Debian/Ubuntu:

```bash
sudo apt-get install -y ffmpeg gcc golang-go nodejs npm
```

O pacote `gcc`/`libc` é necessário para compilar o driver SQLite com cgo. O
binário final não exige Go, Node.js ou npm instalados no servidor de execução;
apenas FFmpeg e as bibliotecas padrão do sistema.

## Build

A partir da raiz do repositório:

```bash
(cd web/frontend && npm ci && npm run build)

export GOPROXY=direct GOSUMDB=off  # somente se o proxy Go não estiver acessível
CGO_ENABLED=1 go build -o camera-server ./cmd/server
go build -o hashgen ./cmd/hashgen
```

O primeiro comando gera `web/frontend/dist`. Essa pasta precisa existir antes
de iniciar o servidor Go e não é versionada no Git.

Verificações do frontend:

```bash
cd web/frontend
npm test
npm run typecheck
npm run build
```

## Configuração segura

Crie a configuração local a partir do exemplo:

```bash
cp configs/config.example.json configs/config.json
```

Gere um hash para a senha do painel e/ou um token dedicado para câmeras externas (`push_ingest`):

```bash
./hashgen "sua-senha-aqui"
# pbkdf2$100000$<salt>$<hash>

./hashgen -token
# token: <token-para-o-dispositivo-remoto>
# ingest_token_hash: sha256$<hash>

./hashgen -secret
# <segredo-aleatorio-para-auth.session_secret>
```

Preencha `configs/config.json` (usando `cameras[]` para múltiplas câmeras ou o bloco legado `camera` para câmera única — ambos são compatíveis):

- `cameras[].id`: identificador único (`a-z`, `0-9`, `-`, `_`);
- `cameras[].name`: nome inicial exibido para a câmera;
- `cameras[].enabled`: ativa/desativa a câmera (`true` por padrão);
- `cameras[].mode`: `rtsp_pull` (câmera RTSP) ou `push_ingest` (câmera externa push);
- `cameras[].rtsp`: URL RTSP real (para `rtsp_pull`);
- `cameras[].ingest_token_hash`: hash do token dedicado (para `push_ingest` habilitada);
- `cameras[].quota_pct`: cota garantida inicial de disco em `%` (soma máxima de `100%`);
- `storage.path`: diretório de gravações, normalmente `/srv/camera`;
- `storage.max_usage`: percentual inicial que inicia a limpeza;
- `storage.target_low`: percentual inicial até onde a limpeza reduz o uso;
- `storage.segment_minutes`: duração inicial dos segmentos;
- `server.port`: porta HTTP;
- `wake_mac`: MAC usado pelo Wake-on-LAN;
- `auth.username`, `auth.password_hash` e `auth.session_secret` (opcional): credenciais da aplicação e segredo HMAC para manter sessões do PWA válidas entre reinícios (se `session_secret` for omitido, o servidor gera e persiste automaticamente em `<storage.path>/.session_secret` com permissão `0600`).

Ajustes operacionais feitos via painel/API (nome amigável, `enabled`, `quota_pct`, `segment_minutes`, `offline_after_seconds`, `max_usage` e `target_low`) são persistidos no banco SQLite (`camera.db` dentro de `storage.path`), preservando `configs/config.json` como somente-leitura sob `systemd` (`ProtectSystem=strict`).

**Nunca versione `configs/config.json`.** Ele pode conter endereço da câmera,
usuário, senha RTSP e hash de autenticação. O arquivo está no `.gitignore`.

## Execução manual

```bash
./camera-server -config configs/config.json
```

A interface ficará disponível em:

```text
http://IP_DO_SERVIDOR:8080
```

## Deploy com systemd

O exemplo abaixo pressupõe execução a partir da raiz do repositório e uso de
`/srv/camera` como armazenamento:

```bash
sudo useradd -r -s /usr/sbin/nologin camera
sudo install -d -o camera -g camera \
  /opt/camera-server \
  /opt/camera-server/configs \
  /opt/camera-server/web/frontend/dist \
  /srv/camera

sudo install -o camera -g camera -m 0755 camera-server \
  /opt/camera-server/camera-server
sudo install -o camera -g camera -m 0640 configs/config.json \
  /opt/camera-server/configs/config.json
sudo cp -a web/frontend/dist/. /opt/camera-server/web/frontend/dist/
sudo chown -R camera:camera /opt/camera-server /srv/camera

sudo cp deploy/camera-server.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now camera-server
sudo systemctl status camera-server
sudo journalctl -u camera-server -f
```

Se `storage.path` for diferente de `/srv/camera`, ajuste `ReadWritePaths` no
arquivo `deploy/camera-server.service`.

## API e streams

Todas as rotas abaixo, exceto `/api/login`, exigem sessão autenticada:

| Método | Rota | Descrição |
|---|---|---|
| POST | `/api/login` | autentica e define o cookie de sessão |
| POST | `/api/logout` | encerra a sessão |
| GET | `/api/health` | health check do servidor e contadores live |
| GET | `/api/status` | status da câmera padrão, gravação, sistema e disco |
| GET | `/api/cameras` | lista todas as câmeras e seu resumo operacional |
| GET | `/api/cameras/{id}/status` | status detalhado de uma câmera |
| GET / PUT | `/api/cameras/{id}/settings` | lê ou edita cota, nome, status ativo e retenção da câmera no SQLite |
| GET / PUT | `/api/storage/settings` | lê ou edita `max_usage` e `target_low` no SQLite |
| POST | `/api/wake` | envia Wake-on-LAN |
| GET | `/api/videos?date=YYYY-MM-DD&camera_id=ID` | lista gravações (com filtro opcional por data e câmera) |
| GET | `/api/videos/dates?camera_id=ID` | datas com gravações (opcionalmente por câmera) |
| GET | `/api/videos/{id}` | detalhes de uma gravação |
| DELETE | `/api/videos/{id}` | exclui uma gravação |
| GET | `/stream/{filename}` | reproduz ou baixa um MP4 |
| GET | `/camera/live.mjpg` | stream ao vivo MJPEG da câmera padrão |
| GET | `/camera/live.m3u8` | playlist HLS ao vivo da câmera padrão |
| GET | `/camera/{segment}` | segmento HLS ao vivo da câmera padrão |
| GET | `/cameras/{id}/live.mjpg` | stream ao vivo MJPEG de uma câmera específica |
| GET | `/cameras/{id}/live.m3u8` | playlist HLS ao vivo de uma câmera específica |
| GET | `/cameras/{id}/{segment}` | segmento HLS ao vivo de uma câmera específica |

Rotas de ingestão para câmeras `push_ingest` (autenticadas via header `Authorization: Bearer <token>` ou `X-Ingest-Token`, nunca por query string):

| Método | Rota | Descrição |
|---|---|---|
| POST | `/api/ingest/{id}/heartbeat` | registra presença/telemetria e retorna `segment_minutes` e `live_viewers` |
| POST | `/api/ingest/{id}/segment` | recebe `.mp4` com validação `ffprobe`, escrita atômica e idempotência |
| POST | `/api/ingest/{id}/live` | recebe frame `image/jpeg` ou stream `multipart/x-mixed-replace` para ao vivo |

## Acesso remoto e PWA no celular

Por padrão, o servidor deve ser usado na rede local. Para acesso externo,
prefira Tailscale ou WireGuard. Não exponha diretamente a porta HTTP no
roteador sem uma camada adicional de segurança.

A interface suporta instalação como **PWA (Progressive Web App)** em tela cheia
(`standalone`), pausando automaticamente o stream ao vivo quando o aplicativo
vai para segundo plano.

No Android/Chrome, a instalação completa como PWA exige **HTTPS**. Com Tailscale,
você pode habilitar HTTPS privado na sua Tailnet sem expor o serviço à Internet:

```bash
sudo tailscale serve --bg 8080
```

Depois, abra `https://<nome-do-notebook>.<sua-tailnet>.ts.net` no celular:

- **Android (Chrome):** menu `⋮` → **Instalar app** (ou **Adicionar à tela inicial**).
- **iOS (Safari):** botão **Compartilhar** → **Adicionar à Tela de Início**.

## Câmeras externas (telefone remoto + Tailscale)

O projeto inclui guia e script de referência em [deploy/remote-phone/README.md](deploy/remote-phone/README.md) e [deploy/remote-phone/push-agent.sh](deploy/remote-phone/push-agent.sh), cobrindo:

- ponte nativa `push_ingest` com fila local (*store-and-forward*), heartbeat e live push via Tailscale;
- uso opcional de apps prontos (Larix Broadcaster / MediaMTX) via `rtsp_pull`.

## Estado e validações

A fundação multi-câmera, o controle de cotas garantidas no SQLite, o aceite de câmeras externas (`push_ingest`), o painel multi-câmera/configurações, os testes de integração Linux com `ffmpeg`/`ffprobe` reais (`internal/api/integration_linux_test.go`), a estabilidade de FFmpeg/HLS/MJPEG e o suporte a PWA estão implementados e cobertos por testes automatizados.

## Limitações conhecidas

- SQLite usa `github.com/mattn/go-sqlite3` e exige cgo durante a compilação;
- a verificação de câmera `rtsp_pull` online testa apenas a porta TCP RTSP;
- HLS pode consumir mais CPU enquanto está sendo assistido;
- gravações e live dependem da disponibilidade real da câmera e do FFmpeg.
