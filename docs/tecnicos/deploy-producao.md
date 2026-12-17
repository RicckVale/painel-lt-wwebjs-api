# Deploy em produção: serviço WhatsApp (whatsmeow, Go)

## Onde roda

| Item | Valor |
|---|---|
| Servidor | Server 2 (192.168.100.201), sem Docker |
| Pasta | `/root/painel-lt-wwebjs-api` (repo `painel-lt-wwebjs-api`, branch `main`) |
| Processo | PM2 `crm-wwebjs-api`, definido em `ecosystem.config.cjs`: binário `whatsmeow/bin/wwebjs-whatsmeow`, `cwd` na raiz do repo |
| Porta | 7118 (no `ecosystem.config.cjs` e no `.env`), público em https://crmwwebjs.opsyn.com.br (Caddy) |
| Estado | `sessions/whatsmeow.db`: credenciais e histórico de todas as sessões. **Não apagar.** As pastas `sessions/baileys-<id>/` são do motor antigo e só servem para rollback. |
| Configuração | `.env` da raiz, lido pelo binário (os nomes não mudaram, inclusive `BAILEYS_*`) |
| Chave de deploy | `/etc/git-deploy/painel-lt-wwebjs-api` |

## Pré-requisito: Go no Server 2 (uma vez)

Em 11/12/2026 o Server 2 **não tem Go** (`go version` não existe). O `go.mod` do whatsmeow exige Go 1.26.0 ou superior. A migração foi compilada e testada com go1.27.5 oficial.

```bash
cd /tmp
curl -fsSLO https://go.dev/dl/go1.27.5.linux-amd64.tar.gz
sha256sum go1.27.5.linux-amd64.tar.gz   # comparar com o hash publicado em https://go.dev/dl/
rm -rf /usr/local/go && tar -C /usr/local -xzf go1.27.5.linux-amd64.tar.gz
echo 'export PATH=$PATH:/usr/local/go/bin' > /etc/profile.d/go.sh
. /etc/profile.d/go.sh && go version    # go version go1.27.5 linux/amd64
```

O `scripts/build.sh` usa `GOTOOLCHAIN=local`, então o Go nunca baixa outro toolchain sozinho. O primeiro build baixa os módulos de proxy.golang.org (cache em `~/go/pkg/mod`).

Se o Server 2 não puder ter Go, há uma alternativa: compilar em outra máquina linux/amd64 com `scripts/build.sh` e copiar `whatsmeow/bin/wwebjs-whatsmeow` para a mesma pasta no servidor. O binário é estático (`CGO_ENABLED=0`) e não depende de nada instalado.

## Deploy do dia a dia (depois do cutover)

```bash
cd /root/painel-lt-wwebjs-api
GIT_SSH_COMMAND="ssh -i /etc/git-deploy/painel-lt-wwebjs-api -o IdentitiesOnly=yes" git pull
scripts/build.sh            # troca o binário de forma atômica; o processo no ar segue com o antigo
pm2 restart crm-wwebjs-api  # SIGTERM: fecha as sessões sem logout, que voltam sozinhas no boot
curl -s http://127.0.0.1:7118/ping
```

Não há `npm install`. O restart não pede QR: as sessões pareadas estão no `whatsmeow.db` e sobem com `AUTO_START_SESSIONS`.

## Cutover Baileys → whatsmeow (uma vez)

**Todos os números vão precisar ler o QR de novo.** As credenciais do Baileys (`sessions/baileys-<id>/`) não migram para o whatsmeow. Combine a janela com o dono e avise os clientes antes.

### 1. Antes da janela

```bash
cd /root/painel-lt-wwebjs-api
mkdir -p /root/backup-wwebjs
# Ponto de rollback: commit e tag do Baileys que está no ar
git rev-parse HEAD | tee /root/backup-wwebjs/commit-baileys.txt
git tag pre-whatsmeow-$(date +%Y%m%d) HEAD
# Sessões que estão no ar agora (lista para conferir o repareamento)
curl -s -H "x-api-key: $(grep ^API_KEY= .env | cut -d= -f2-)" http://127.0.0.1:7118/session/getSessions \
  | tee /root/backup-wwebjs/sessoes-antes.json
```

### 2. Na janela

```bash
cd /root/painel-lt-wwebjs-api
# Backup do estado (credenciais Baileys = rollback sem QR) e do .env
tar -czf /root/backup-wwebjs/sessions-$(date +%F-%H%M).tgz sessions
cp .env /root/backup-wwebjs/env-$(date +%F-%H%M)

GIT_SSH_COMMAND="ssh -i /etc/git-deploy/painel-lt-wwebjs-api -o IdentitiesOnly=yes" git pull
scripts/build.sh --test            # gofmt, vet, testes e binário
node scripts/contract-p0.mjs       # 61 rotas P0 contra o binário novo (porta livre, sessões temporárias)

# Troca do processo: o SIGTERM do PM2 fecha o Baileys sem logout (credenciais ficam para o rollback)
pm2 delete crm-wwebjs-api
pm2 start ecosystem.config.cjs
pm2 save
pm2 logs crm-wwebjs-api --lines 30 --nostream   # "Server running on port 7118"
curl -s http://127.0.0.1:7118/ping              # {"success":true,"message":"pong"}
curl -s https://crmwwebjs.opsyn.com.br/ping
```

O `.env` não precisa mudar. `BAILEYS_LOG_LEVEL`, `BAILEYS_FETCH_LATEST_VERSION`, `WWEBJS_BROWSER_MARKER` e `CLEANUP_ORPHAN_BROWSERS_ON_STARTUP` passam a ser ignoradas e podem sair depois.

### 3. Repareamento de cada número

Depois da troca, o `whatsmeow.db` está vazio. `GET /session/getSessions` devolve `[]` e o status de toda instância é `session_not_found`.

- O cron `checkInstancesHealth` do `api/` (a cada 5 min) chama o `start` das instâncias com `autoOn` que não estão no serviço. Cada uma passa a gerar QR (webhook `qr`), e o CRM mostra a instância em QR Code.
- O QR troca sozinho (60 s o primeiro, 20 s os seguintes) e o serviço Go continua gerando QR até alguém parear ou a sessão ser encerrada.
- **Atenção ao limite de 15 min do `api/`.** Se ninguém lê o QR em 15 min, o ingest (`wwebjs-ingest.service.ts`, `QR_ABANDON_TIMEOUT_MS`) marca a instância como `DESCONECTADO` (`qr_timeout`). A partir daí ele ignora os QRs seguintes daquela sessão até chegar um `ready` ou `disconnected`. O relógio fica em memória, então **Conectar** de novo não basta. Contorno: `pm2 restart crm-chat-backend` (zera o relógio de todas as instâncias) e então **Conectar**. Por isso, faça o repareamento com o cliente já de celular na mão, em lotes, logo depois da troca.
- No celular: WhatsApp → Aparelhos conectados → Conectar um aparelho → ler o QR. O código de pareamento também funciona (`POST /session/requestPairingCode/:id`).
- O aparelho novo aparece como **Chrome (Mac OS)**, o mesmo nome do Baileys. O aparelho antigo do Baileys continua na lista (com "ativo por último" antes do cutover). **Não remova o antigo** até o fim da estabilização: é ele que permite o rollback sem QR. Se o celular já tem 4 aparelhos conectados, ele recusa o quinto. Nesse caso, remova primeiro um aparelho que não seja o do Floume.
- Para conferir cada número: estado `CONNECTED` no CRM (ou `GET /session/status/:id`), uma mensagem recebida aparecendo no inbox e uma enviada pelo CRM chegando no celular. Compare com `/root/backup-wwebjs/sessoes-antes.json` até todos voltarem.
- O histórico chega pelo `history_ready` depois do pareamento. Mensagens com mais de 15 min (`BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS`) não disparam chatbot nem notificação.

### 4. Estabilização

- Acompanhar por alguns dias `pm2 logs crm-wwebjs-api` (quedas, `CONNECTION_LOST`, `auth_failure`) e o inbox do CRM.
- Fim da estabilização: os clientes removem o aparelho antigo do Baileys no celular, e as pastas `sessions/baileys-*` saem, com backup antes (o `tar` do passo 2 já serve).

## Rollback para o Baileys

Funciona sem QR enquanto o aparelho antigo do Baileys continuar conectado no celular e a credencial em `sessions/baileys-<id>/` estiver intacta. O Go não lê nem apaga essas pastas. Se o aparelho foi removido no celular, aquele número precisa de QR de novo.

```bash
cd /root/painel-lt-wwebjs-api
pm2 delete crm-wwebjs-api                  # para o Go (sem logout)
git checkout pre-whatsmeow-AAAAMMDD        # ou: git checkout "$(cat /root/backup-wwebjs/commit-baileys.txt)"
npm install
pm2 start server.js --name crm-wwebjs-api  # como era antes do cutover
pm2 save
curl -s http://127.0.0.1:7118/ping
```

- Nunca rode os dois motores ao mesmo tempo contra o mesmo `api/`: os webhooks chegariam em dobro.
- O `sessions/whatsmeow.db` fica parado na pasta. Para tentar o whatsmeow de novo, volte para a `main` (`git checkout main`) e repita o passo 2 a partir do `scripts/build.sh`. As sessões pareadas no Go voltam sem QR.
- Os números pareados no whatsmeow ficam com um aparelho a mais no celular, que pode ser removido.
- Mensagens recebidas durante o período no Go já estão no banco do CRM. O rollback não as perde.

## Histórico de Modificações Recentes

- Junção de `ambiente/nickolas` na `main` (só o bloco do Arquivista no README): `../2026/12/semana-51/17122026_melhoria_juncao_ambiente_nickolas.md`.
- 11/12/2026 — criado com o cutover para o whatsmeow: Go no Server 2, PM2 apontando para o binário, repareamento por QR e rollback por tag. Ver `../2026/12/semana-50/11122026_implementacao_cutover_whatsmeow.md`
