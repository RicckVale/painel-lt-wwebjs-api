# Implementação: cutover do Baileys para o whatsmeow (fatia 5)

Data: 11/12/2026. Repositório: `wwebjs` (e um ajuste de texto no `api`). Depois desta fatia, o serviço Go em `whatsmeow/` é o único motor do repositório.

## Problema

O dono decidiu trocar o Baileys pelo whatsmeow e remover o Baileys ao final. As fatias 1 a 4 entregaram o contrato e o serviço Go, mas faltava:

- **Rotas P0 sem dono no Go.** `getClassInfo`, `getState`, `getWWebVersion` e `setStatus` (usadas pelo `api/`) e mais 14 rotas de conta em `/client` estavam na lista `pendingRoutes`. Sem `getClassInfo`, o CRM não pega nome e número da instância conectada.
- Nenhum teste comparava as rotas P0 do contrato com o binário rodando.
- O repositório ainda era um projeto Node, com Baileys, Express, jest, Dockerfile com Chrome e CI em npm.
- Não havia procedimento de produção para o binário nem para o repareamento e o rollback.

## O que mudou

- **`whatsmeow/internal/handlers/client`** (novo, com testes): `getClassInfo` (`sessionInfo` com `pushname`, `wid`, `me`, `lid`, `platform`, `engine:"whatsmeow"`), `getState`, `getWWebVersion`, `setStatus`, `setDisplayName` (app-state), `setProfilePicture`/`deleteProfilePicture` (só JPEG), `sendPresenceAvailable`/`Unavailable`. Auto-download, `openChatWindow*`, `resetState`, `runMethod` e `setBackgroundSync` respondem 501. Registrado em `internal/server/registry.go`. Agora `pendingRoutes` só tem `/localCallbackExample`, que depende de `ENABLE_LOCAL_CALLBACK_EXAMPLE`.
- **`scripts/contract-p0.mjs`** (novo): Node 20+, sem dependências. Lê a tabela 1.3 do contrato e sobe o binário numa porta livre, com sessões temporárias e webhook desligado. Para cada uma das 61 rotas P0, confere 403 sem `x-api-key`, se a rota existe, 422 com sessionId inválido e a resposta de sessão inexistente no formato que o `api/` espera. `--live` abre uma sessão real sem parear (start 202, QR, status, segundo start, terminate). `--url`/`--key` testam um serviço já no ar.
- **Removido**: `src/` (Express, controllers, `src/baileys/`, `sessions.js`, `historySync.js`, `browserOrphans.js`), `tests/` (jest, `baileys.test.js`), `server.js`, `swagger.js`, `package.json`/`package-lock.json` (`@whiskeysockets/baileys` e o resto), `.eslintrc.js`, `assets/` e o workflow de push para o Docker Hub do upstream.
- **Build e processo**:
  - `scripts/build.sh` compila com `CGO_ENABLED=0` e troca o binário de forma atômica. Com `--test`, roda antes gofmt, vet e testes.
  - `ecosystem.config.cjs` define o PM2 `crm-wwebjs-api`: binário na porta 7118, `cwd` na raiz e `kill_timeout` de 25 s.
  - Dockerfile multi-stage (golang 1.27 → distroless static) e compose montando `./sessions`.
  - A CI de PR roda gofmt, build, vet, testes e o contrato P0.
- **Docs**:
  - README e `.env.example` reescritos para o Go. Os nomes `BAILEYS_*` continuam, e as variáveis do Baileys e do Chrome estão listadas como ignoradas.
  - `docs/tecnicos/deploy-producao.md` (novo): Go no Server 2, deploy, cutover, repareamento e rollback.
  - `sessions.md` agora descreve as sessões do Go. O conteúdo do Baileys foi para "Legado" e o histórico ficou intacto.
  - `whatsmeow.md` e `whatsmeow-contrato.md` atualizados.
- **`api/`** (só texto, sem mudança de comportamento): um comentário em `wwebjs.service.ts` e a visão geral de `docs/tecnicos/wwebjs.md` não falam mais em "Baileys" como motor atual.

## Decisões

- **Rotas que faltavam foram feitas aqui**, não deixadas para depois. Sem as quatro P0, a troca quebraria o `api/`. As outras 14 eram triviais ou 501.
- `getState` sem sessão em memória responde 404 `session_not_found`. O Node respondia 500 com a mensagem interna do erro.
- `setBackgroundSync` passa a responder 501. No Baileys, ele ligava o histórico completo das próximas conexões. No Go, a regra é fixa: histórico completo só depois do pareamento. O `api/` não chama essa rota.
- O texto `not_supported_by_baileys` continua: é contrato público e o `api/` não depende dele.
- O `swagger.json` fica como referência das rotas. O Go não o serve: `ENABLE_SWAGGER_ENDPOINT` não tem efeito.
- PM2 com `interpreter: 'none'` e `cwd` na raiz. Assim o binário lê o mesmo `.env` e o mesmo `./sessions` de antes, sem mudar o `.env` de produção.

## Validação

Toolchain: go1.27.5 oficial, numa pasta temporária do workspace. O Server 2 continua sem Go.

- `scripts/build.sh --test`: gofmt sem diferenças, `go vet ./...` sem avisos, todos os pacotes passam e o binário compila (cerca de 20 MB).
- `go test ./internal/handlers/client ./internal/server`: passa. O `TestEveryContractRouteIsMounted` não acusa nenhuma rota faltando.
- `node scripts/contract-p0.mjs`: `Contrato: 149 rotas, 61 P0. Verificações: 301. Falhas: 0.`
- `node scripts/contract-p0.mjs --live`: 306 verificações, 0 falhas. Sessão real contra o WhatsApp, sem parear.
- Prova de que o teste pega regressão: um binário sem o módulo de cliente deu 12 falhas e exit 1.
- `node -e "require('./ecosystem.config.cjs')"` e `bash -n scripts/build.sh`: ok.
- `api/`: `npx tsc --noEmit -p tsconfig.json` sem erros (só um comentário mudou).

Não validado:
- `docker build`: o Dockerfile não foi construído.
- O workflow da CI não rodou.
- PM2 com o `ecosystem.config.cjs`: a porta 7118 é a de produção neste servidor.
- Pareamento real com um celular.

## Sem paridade (diferenças conhecidas em relação ao Baileys)

- Respondem 501 (levantado no registro do Go):
  - Regressão em relação ao Baileys (lá funcionavam): `/client/setBackgroundSync` e `/message/getMentions`.
  - Canais eram todos 501 no Baileys e agora funcionam no Go, menos o envio de mídia, localização, contato e enquete (`/channel/sendMessage` só manda texto).
  - Já eram 501 no Baileys:
    - etiquetas: `/client/getLabels`, `getLabelById`, `getChatLabels`, `getChatsByLabelId`, `addOrRemoveLabels`, `/chat/getLabels`, `changeLabels`;
    - `/client` e `/contact`: `getCommonGroups`, `getCountryCode`, `getFormattedNumber`, `getContactDeviceCount`, `setAutoDownload*`, `resetState`, `openChatWindow*`;
    - `runMethod` em `/client`, `/chat`, `/groupChat` e `/message`;
    - `/message/getInfo`, `getOrder`, `getPayment`, `getReactions`, `getPollVotes`;
    - `/session/getPageScreenshot`.
- Erros internos agora são códigos curtos (`set_status_failed`, `message_send_failed`…), não o texto do erro.
- `POST /message/delete` sem `everyone` só remove do armazenamento local.
- Recibo de grupo não vira `message_ack` (igual ao Baileys).
- Variáveis lidas sem efeito: `BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS`, `BAILEYS_STORE_PERSIST_MESSAGES_PER_CHAT`, `BAILEYS_SYNC_FULL_HISTORY`, `BAILEYS_KEEP_ALIVE_INTERVAL_MS`, `BAILEYS_CONNECT_TIMEOUT_MS`, `BAILEYS_PROBE_TIMEOUT_MS` e `ENABLE_SWAGGER_ENDPOINT`.
- O texto do QR é a URL do whatsmeow (`https://wa.me/settings/linked_devices#…`). O `api/` trata como opaco.

## Pendente

- Instalar Go 1.26+ no Server 2 (comandos em `deploy-producao.md`) ou compilar fora e copiar o binário.
- Parear de verdade com um número de teste (QR e código) antes do corte. Conferir `ready`, mensagem recebida e enviada, mídia, `history_ready` e logout.
- Combinar com o dono a janela e o aviso de repareamento aos clientes. Todos os números leem o QR de novo.
- **`api/`, limite de 15 min do QR**: passados 15 min sem leitura, o ingest ignora QRs novos daquela sessão até um `ready`/`disconnected`. O relógio fica em memória, e **Conectar** de novo não basta. Contorno no cutover: `pm2 restart crm-chat-backend`. A correção (zerar o relógio no `startInstance`) fica para outra tarefa.
- Depois da estabilização: apagar `sessions/baileys-*` (com backup) e tirar do `.env` as variáveis ignoradas.
- `docker build` e a CI nova ainda não rodaram.
