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
- visualização ao vivo;
- lista, reprodução, download e exclusão de gravações;
- player responsivo;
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

- `internal/recorder`: supervisiona o FFmpeg e grava segmentos de 10 minutos;
- `internal/storage`: indexa gravações no SQLite e remove vídeos antigos conforme
  os limites de uso do disco;
- `internal/database`: persiste os metadados das gravações;
- `internal/api`: API REST e servidor dos assets compilados do frontend;
- `internal/auth`: autenticação por cookie e senha com
  PBKDF2-HMAC-SHA256;
- `internal/monitor`: verifica a conectividade TCP da câmera.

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

Gere um hash para a senha:

```bash
./hashgen "sua-senha-aqui"
# pbkdf2$100000$<salt>$<hash>
```

Preencha `configs/config.json`:

- `camera.name`: nome exibido para a câmera;
- `camera.rtsp`: URL RTSP real;
- `storage.path`: diretório de gravações, normalmente `/srv/camera`;
- `storage.max_usage`: percentual que inicia a limpeza;
- `storage.target_low`: percentual até onde a limpeza reduz o uso;
- `storage.segment_minutes`: duração dos segmentos;
- `server.port`: porta HTTP;
- `wake_mac`: MAC usado pelo Wake-on-LAN;
- `auth.username` e `auth.password_hash`: credenciais da aplicação.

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
| GET | `/api/status` | status da câmera, gravação, sistema e disco |
| POST | `/api/wake` | envia Wake-on-LAN |
| GET | `/api/videos?date=YYYY-MM-DD` | lista gravações de uma data |
| GET | `/api/videos/{id}` | detalhes de uma gravação |
| DELETE | `/api/videos/{id}` | exclui uma gravação |
| GET | `/stream/{filename}` | reproduz ou baixa um MP4 |
| GET | `/camera/live.mjpg` | stream ao vivo MJPEG |
| GET | `/camera/live.m3u8` | playlist HLS ao vivo |
| GET | `/camera/{segment}` | segmento HLS ao vivo |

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

## Melhorias futuras do backend

O backend atual permanece funcional e será analisado separadamente antes de
qualquer refatoração. Possíveis linhas de evolução:

- supervisão mais explícita de processos FFmpeg;
- redução de processos duplicados para clientes live simultâneos;
- métricas e health checks;
- melhorias de concorrência e indexação SQLite;
- rotação e proteção de logs;
- validação mais forte da configuração;
- testes de integração Linux;
- suporte futuro a múltiplas câmeras.

## Limitações conhecidas

- SQLite usa `github.com/mattn/go-sqlite3` e exige cgo durante a compilação;
- a verificação de câmera online testa apenas a porta TCP RTSP;
- HLS pode consumir mais CPU enquanto está sendo assistido;
- a separação/dewarping de duas visões da câmera ainda não é feita pelo
  frontend;
- gravações e live dependem da disponibilidade real da câmera e do FFmpeg.
