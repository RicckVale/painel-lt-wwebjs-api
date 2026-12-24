# Módulo: serviço Go sobre whatsmeow (`whatsmeow/`)

## Visão geral

Serviço em Go que vai substituir o motor Baileys. Expõe a mesma API HTTP, os mesmos webhooks e o mesmo WebSocket do wwebjs em Node, para o `api/` e o `web/` não mudarem. O contrato (rotas, eventos, mapeamento) está em `whatsmeow-contrato.md`.

Estado em 11/12/2026: **único motor do repositório** (cutover). As 149 rotas do contrato estão registradas; `/localCallbackExample` só existe com `ENABLE_LOCAL_CALLBACK_EXAMPLE=true`, como no Node. O Baileys foi removido. Deploy, repareamento por QR e rollback ficam em `deploy-producao.md`. Pareamento real com celular ainda não foi testado.

## Como compilar e testar

Módulo próprio em `whatsmeow/` (`go.mod` com `go 1.26.0`, o mínimo exigido pelo whatsmeow). Não usa CGO.

```
scripts/build.sh --test                         # gofmt, vet, testes e bin/wwebjs-whatsmeow (na raiz do repo)
node scripts/contract-p0.mjs [--live]           # contrato das 61 rotas P0 contra o binário
cd whatsmeow && go test ./...                   # testes sem rede
WHATSMEOW_LIVE_TEST=1 go test ./internal/server -run TestLiveSessionQR -v   # fumaça com rede, sem parear
```

**Go não está instalado no Server 2.** As fatias usaram um toolchain oficial (go1.27.5) baixado numa pasta temporária do terminal. A instalação no servidor está em `deploy-producao.md`.

## Pacotes

| Pacote | Papel | Espelha no Node |
|---|---|---|
| `cmd/server` | lê config, abre o banco, sobe HTTP, restaura sessões, encerra no SIGTERM/SIGINT sem logout | `server.js` |
| `internal/config` | variáveis de ambiente, mesmos nomes do `.env` atual | `src/config.js` |
| `internal/store` | SQLite único `<SESSIONS_PATH>/whatsmeow.db`: sqlstore do whatsmeow + tabela `session_map` | pastas `baileys-<id>/` |
| `internal/session` | `Manager` (mapa de sessões, trava por sessão) e `Session` (estado, QR, reconexão, eventos) | `src/sessions.js` + conexão do `baileys/client.js` |
| `internal/events` | nomes dos `dataType`, payloads, `Publisher` (webhook + WebSocket) e serializador básico de mensagem | `initializeEvents` |
| `internal/webhook` | entrega HTTP dos eventos | `triggerWebhook` (`src/utils.js`) |
| `internal/ws` | WebSocket por sessão | `src/websocket.js` |
| `internal/jid` | JID do whatsmeow → id no formato whatsapp-web.js | `src/baileys/jid.js` |
| `internal/httpapi` | tipos de rota, `Deps` e respostas (`SendError`, `SendNotSupported`) | `sendErrorResponse` |
| `internal/server` | registro de rotas, middlewares, CORS e upgrade de WebSocket | `src/routes.js`, `src/middleware.js`, `src/app.js` |
| `internal/handlers/health`, `internal/handlers/session` | `/ping`, `/localCallbackExample`, `/session/*` | `healthController.js`, `sessionController.js` |
| `internal/msgstore`, `internal/messaging`, `internal/serialize`, `internal/media` | motor de mensagens: tabela `wm_messages`, serializador completo, envio, mídia e webhooks de mensagem | `src/baileys/serialize.js`, envio do `client.js` |
| `internal/chatstore` | lista de conversas e cópia das mensagens para `getChats`/`fetchMessages` (`floume_chats`, `floume_messages`), histórico sob demanda, eventos de conversa e de grupo | `src/baileys/store.js`, `historySync.js` |
| `internal/handlers/client` | conta e conexão em `/client/*`: `getClassInfo`, `getState`, `getWWebVersion`, `setStatus`, `setDisplayName`, foto de perfil, presença; 501 no que não tem equivalente | parte do `clientController.js` |
| `internal/handlers/messages`, `chat`, `contact`, `groupchat`, `channel` | rotas de cada área (um pacote por área; `handlers/common` tem o que é comum) | `messageController.js`, `chatController.js`, `contactController.js`, `groupChatController.js`, `channelController.js` e parte do `clientController.js` |

## Como plugar rotas novas (próximas fatias)

O registro fica em `internal/server/registry.go`. Uma fatia nova cria o seu pacote em `internal/handlers/<grupo>` com uma função `Routes(deps httpapi.Deps) []httpapi.Route` e acrescenta **uma linha** em `server.Modules`. Nada mais no servidor muda.

Cada `httpapi.Route` declara o que o servidor aplica:

- `Public: true` dispensa o `x-api-key` (só `/ping` usa).
- `Session: httpapi.SessionName` valida o formato do `sessionId` (422), como as rotas `/session/*`.
- `Session: httpapi.SessionConnected` valida o formato e exige sessão conectada (404 `session_not_found` ou `session_not_connected`). É o que `/client`, `/chat`, `/groupChat`, `/message`, `/contact` e `/channel` usam.
- `RateLimit: true` aplica o limite por IP.

Dentro do módulo, `deps.Sessions` dá acesso ao `Manager`:

- `Client(sessionId)` devolve o `*whatsmeow.Client` da sessão.
- `OnEvent(hook)` recebe todos os eventos do whatsmeow de todas as sessões, depois do tratamento do núcleo. É por aqui que mensagens, chats e contatos alimentam os seus stores.
- `SetSerializer(...)` troca o `events.BasicSerializer` pelo serializador completo de mensagens.
- `Publisher()` e `Session.Publish(dataType, data)` enviam eventos ao webhook e ao WebSocket.
- `Store()` dá a conexão SQLite para as tabelas novas (`chats`, `messages`, `contacts`).

Recurso sem suporte responde com `httpapi.SendNotSupported(w)`: 501 com o texto `not_supported_by_baileys`. **Decisão do cutover: o texto fica**, mesmo sem Baileys. O `api/` não lê esse texto (trata qualquer erro HTTP como falha), mas ele é contrato público da API e trocar não traz ganho.

## Conta e conexão (`internal/handlers/client`)

| Rota | Resposta | Origem no whatsmeow |
|---|---|---|
| `GET /client/getClassInfo/:id` | `{success, sessionInfo:{pushname, wid, me, lid, platform, engine:"whatsmeow"}}` | `Store.PushName` (ou `BusinessName`), `Store.ID`, `Store.GetLID()`, `Store.Platform` |
| `GET /client/getState/:id` | `{success, state}` com o estado da sessão; sessão fora da memória responde 404 `session_not_found` (o Node estourava 500) | `Session.State()` |
| `GET /client/getWWebVersion/:id` | `{success, result:"2.3000.x"}`: versão do protocolo que o whatsmeow anuncia (vem do `go.mod`) | `store.GetWAVersion()` |
| `POST /client/setStatus/:id` | `{success:true}` | `SetStatusMessage` |
| `POST /client/setDisplayName/:id` | `{success, result:true}`; nome vazio responde 400 | app-state `BuildSettingPushName` |
| `POST /client/setProfilePicture/:id`, `DELETE /client/deleteProfilePicture/:id` | `{success, result:true}`; só JPEG (conferido pelo conteúdo, 400 fora disso) | `SetGroupPhoto` com JID vazio (foto da própria conta) |
| `POST /client/sendPresenceAvailable/:id`, `sendPresenceUnavailable` | `{success:true}` | `SendPresence` |
| `setAutoDownload*`, `openChatWindow*`, `resetState`, `runMethod`, `setBackgroundSync` | 501 | sem equivalente |

`setBackgroundSync` respondia 200 no Baileys (ligava o `syncFullHistory` das próximas conexões). No Go é 501: o histórico completo segue a regra fixa (só depois do pareamento). O `api/` não chama essa rota.

## Quem publica cada webhook

Motor de mensagens e chatstore recebem os mesmos eventos do whatsmeow. Para o CRM não receber nada em dobro, cada webhook tem **um** publicador (ligação em `internal/chatstore/link.go`, feita por `chatstore.For`):

| Webhook | Publicador |
|---|---|
| `message`, `message_create` (ao vivo e histórico novo dentro da janela), `message_ack`, `message_reaction`, `message_edit`, `message_revoke_everyone`, `media` | núcleo + motor de mensagens (`internal/messaging`) |
| `history_ready`, `unread_count`, `chat_archived`, `chat_muted`/`unmuted`, `chat_pinned`/`unpinned`, `group_join`/`leave`/`admin_changed` | `internal/chatstore` |

O chatstore lê as mensagens guardadas com `messaging.Service.StoredSerializer()`, que não grava nem deduplica. Não use o serializador do núcleo (`Service.Message`) para isso: ele esconde id já visto e guarda estado em memória. O que a API envia, edita ou apaga entra no chatstore por `OnOwnMessage`.

Cada rota HTTP é registrada por um módulo só (padrão duplicado derruba a subida). O teste `internal/server/contract_test.go` sobe o registro de produção e confere as 149 rotas do contrato.

## Sessões

Estados (`GET /session/status/:id`, campo `state`), iguais aos do `BaileysClient`:

| Estado | Quando |
|---|---|
| `STARTING` | sem pareamento, conectando, ainda sem QR |
| `UNPAIRED` | QR disponível; ou sessão encerrada por logout ou bloqueio |
| `OPENING` | pareada, conectando ou reconectando |
| `CONNECTED` | pronta |
| `CONFLICT` | outra conexão assumiu a mesma credencial |

Regras:

- `start` devolve na hora (`202`). A conexão corre em segundo plano. Sessão já em memória responde `session_initialization_in_progress` ou `session_already_connected`. Sessão morta (logout, conflito, bloqueio) é descartada e recriada.
- **QR**: o whatsmeow entrega uma lista de códigos por conexão. O primeiro vale 60 s e os seguintes 20 s. Cada troca publica o evento `qr`. Quando a lista acaba, a sessão reconecta para gerar outros, até alguém parear ou a sessão ser encerrada.
- O texto do QR tem o formato atual do whatsmeow: `https://wa.me/settings/linked_devices#<ref>,<chaves>`. O `api/` trata o QR como texto opaco, então nada muda para ele.
- **Pareamento por código**: `POST /session/requestPairingCode/:id` espera o primeiro QR (até 20 s) e chama `PairPhone` com o nome `Chrome (Mac OS)`, o mesmo perfil que o Baileys usava. O aparelho aparece no celular como Chrome em Mac OS.
- **Reconexão**: sessão pareada usa a reconexão do próprio whatsmeow (espera de `falhas × 2 s`, com teto de 30 s). Depois de 3 falhas seguidas o CRM recebe `disconnected` com `CONNECTION_LOST`, uma vez por queda.
- **Watchdog** (`BAILEYS_PROBE_INTERVAL_MS`): sessão pareada sem socket por duas rodadas é reconectada; sessão conectada sem receber mensagem nem recibo por `BAILEYS_INBOUND_SILENCE_MS` tem a conexão reiniciada. Keep-alive sem resposta `BAILEYS_PROBE_MAX_FAILURES` vezes seguidas também reinicia a conexão.
- **Restauração**: com `AUTO_START_SESSIONS`, todas as linhas do `session_map` sobem no boot. Só existe linha para sessão pareada.
- **App state corrompido** (`internal/session/appstate.go`): `AppStateSyncError` com `mismatching LTHash` ou `mismatching patch MAC` gera um full sync se o erro veio de um patch incremental. Se veio do snapshot do full sync, o serviço pede a coleção ao celular (`BuildAppStateRecoveryRequest`), porque repetir o full sync baixaria o mesmo snapshot. Cada ação vale uma vez por coleção a cada 30 min, sempre em goroutine (o evento sai com o lock do app state preso). Um minuto depois de cada conexão, as coleções sem versão local são buscadas de novo (`onlyIfNotSynced`).
- `stop` e o encerramento do processo desconectam sem logout: a credencial fica no banco.
- `terminate` em sessão conectada faz `Logout` no WhatsApp. **Se o logout falhar, nada é apagado e a rota responde 500**, para não deixar um aparelho fantasma no celular. Sessão desconectada tem a credencial apagada só localmente, como o Node faz hoje.
- Logout feito pelo celular: o whatsmeow apaga o device sozinho; a sessão sai da memória e do `session_map`, e o próximo `start` gera QR novo.

## Eventos publicados nesta fatia

`qr`, `code`, `change_state`, `authenticated`, `ready`, `disconnected`, `auth_failure`, `message`, `message_create`, `message_ack`. Formatos na seção 2 do contrato.

| Evento do whatsmeow | Publicado |
|---|---|
| `Connected` | `change_state` (`CONNECTED`), `authenticated`, `ready` |
| `LoggedOut` 401 | `disconnected` `LOGOUT` |
| `LoggedOut` 403 ou 406, `TemporaryBan`, `ConnectFailure` não temporário | `auth_failure` + `disconnected` `FORBIDDEN` |
| `ClientOutdated` | `auth_failure` + `disconnected` `MULTIDEVICE_MISMATCH` |
| `StreamReplaced` | `disconnected` `CONFLICT` |
| 3 falhas de reconexão | `disconnected` `CONNECTION_LOST` |
| `Message` de terceiros | `message` |
| `Message` própria (enviada pelo celular) | `message_create` |
| `Receipt` entregue, lido ou reproduzido em conversa 1:1 | `message_ack` com 2, 3 ou 4 |

O `events.BasicSerializer` cobre texto e os metadados de mídia. Ficam para a fatia de mensagens: webhook `media`, reação, edição, revogação, enquete, `history_ready`, recibos de grupo e o ack 1 no retorno do envio.

## Mensagens (fatia 3)

O motor fica em `internal/messaging` e se liga ao núcleo só por `Sessions.SetSerializer` e `Sessions.OnEvent` (em `messaging.Shared`, chamado por `messagehandlers.Routes`). Rotas em `internal/handlers/messages`, uma por arquivo; a lógica fica no motor, atrás da interface `messages.Service` (testes usam fake).

| Pacote | Papel |
|---|---|
| `internal/serialize` | proto do whatsmeow → formato do `serialize.js` (ids, from/to/author, LID → `@c.us`, tipo, corpo, quoted, mídia, menções, location, vCards, enquete, reação) |
| `internal/media` | preparo de mídia para envio e download por URL (teto `MAX_ATTACHMENT_SIZE`, link-local bloqueado) |
| `internal/msgstore` | tabela `wm_messages` no `whatsmeow.db`, com o proto de cada mensagem; teto `BAILEYS_STORE_MAX_MESSAGES_PER_CHAT` |
| `internal/messaging` | webhooks de mensagem, envio, ações e histórico; tudo via interface `WAClient` |

Webhooks: `message` (+ `media`), `message_create` (uma vez por id, inclusive o eco do envio pela API, que o whatsmeow não devolve como evento), `message_ack` (1 no retorno do envio; 2, 3, 4 por recibo 1:1; o armazenamento só sobe o ack), `message_reaction`, `message_edit`, `message_revoke_everyone`, `history_ready`.

Regras:
- **Histórico só vira webhook para id novo e dentro de `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS`**; o resto fica no `wm_messages` e chega ao CRM por `fetchMessages` (`messaging.Service.List`, rota na fatia 4). Falha ao gravar o lote = nenhum webhook do lote. `ON_DEMAND` não dispara `history_ready`.
- Recibo de grupo não vira `message_ack` (paridade com o Baileys, que emite `message-receipt.update` sem converter).
- "Mensagem não encontrada" responde 500, como no Node: 404 nessas rotas significa sessão inexistente para o `api/`.
- `POST /message/delete` sem `everyone` só remove do armazenamento local (o whatsmeow não tem "apagar para mim").
- Nova sessão de outra conta apaga as mensagens antigas da sessão na conexão; `LoggedOut` apaga todas.


## Webhook

Igual ao `triggerWebhook` do Node: `POST` na URL da sessão (`<SESSIONID>_WEBHOOK_URL` ou `BASE_WEBHOOK_URL`), corpo `{"dataType","data","sessionId"}`, header `x-api-key` com a `API_KEY`. **Sem assinatura e sem retentativa**: falha só gera log. `ready` e `authenticated` saem sem a chave `data`.

Diferença interna: a entrega passa por uma fila de 2000 eventos com 16 envios simultâneos e timeout de 30 s por requisição. Fila cheia descarta o evento com log de erro, em vez de acumular memória sem limite.

## Decisões desta fatia

- **`authenticated` sai junto com `ready`, na conexão aberta**, como o wwebjs atual faz. A tabela do contrato sugeria publicar `authenticated` já no `PairSuccess`, mas o `api/` marca a instância como conectada ao receber `authenticated`, e nesse momento as rotas ainda responderiam `session_not_connected`.
- **Driver SQLite sem CGO validado**: `modernc.org/sqlite` entregue ao sqlstore por `NewWithDB(db, "sqlite3")` migra, grava, lê e apaga device (teste em `internal/store`). O binário compila com `CGO_ENABLED=0`.
- **O contexto passado a `ConnectContext` vale pela vida da conexão** (keep-alive, fila de eventos, reconexão). Não pode ter timeout. Por isso `BAILEYS_CONNECT_TIMEOUT_MS` ainda não é aplicado.
- **Erros internos não vão na resposta**: onde o Node devolvia `error.message`, o Go devolve um código curto (`session_start_failed`, `session_stop_failed`, `session_restart_failed`, `session_terminate_failed`, `session_flush_failed`, `pairing_code_request_failed`, `qr_image_failed`) e o detalhe fica no log. O `api/` não depende do texto desses erros.
- Rate limit só na rota `/localCallbackExample`, como em `src/routes.js`.
- Rota inexistente responde `404 {"success":false,"error":"Not Found"}` em JSON (o Express respondia HTML).
- WebSocket aceita `{BASE_PATH}/ws/{sessionId}`. O Node monta o prefixo como `${basePath}/ws/`, que com `BASE_PATH=/` vira `//ws/`; o Go aceita os dois.

## Variáveis de ambiente

Mesmos nomes do `.env` atual (tabela na seção 5.3 do contrato). Já aplicadas: `PORT`, `ENV_PATH`, `SESSIONS_PATH`, `API_KEY`, `BASE_WEBHOOK_URL`, `<SESSIONID>_WEBHOOK_URL`, `ENABLE_WEBHOOK`, `DISABLED_CALLBACKS`, `ENABLE_WEBSOCKET`, `BASE_PATH`, `TRUST_PROXY`, `ALLOWED_ORIGINS`, `RATE_LIMIT_MAX`, `RATE_LIMIT_WINDOW_MS`, `LOG_LEVEL`, `MAX_ATTACHMENT_SIZE` (teto do corpo), `SET_MESSAGES_AS_SEEN`, `MARK_ONLINE_ON_CONNECT` (padrão `false`, evita suprimir push no celular ao conectar), `AUTO_START_SESSIONS`, `ENABLE_LOCAL_CALLBACK_EXAMPLE`, `BAILEYS_PROBE_INTERVAL_MS`, `BAILEYS_PROBE_MAX_FAILURES`, `BAILEYS_INBOUND_SILENCE_MS`, `BAILEYS_DEFAULT_QUERY_TIMEOUT_MS`, `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS`.

Aplicadas pela fatia de mensagens: `BAILEYS_HISTORY_READY_DEBOUNCE_MS`, `BAILEYS_STORE_MAX_MESSAGES_PER_CHAT`; `MAX_ATTACHMENT_SIZE` também limita mídia por URL e o webhook `media`.

Lidas mas ainda sem efeito (entram com as próximas fatias): `BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS`, `BAILEYS_STORE_PERSIST_MESSAGES_PER_CHAT` e os demais `BAILEYS_STORE_*`, `BAILEYS_SYNC_FULL_HISTORY`, `BAILEYS_KEEP_ALIVE_INTERVAL_MS`, `BAILEYS_CONNECT_TIMEOUT_MS`, `BAILEYS_PROBE_TIMEOUT_MS`, `ENABLE_SWAGGER_ENDPOINT`. O keep-alive do whatsmeow é fixo (ping a cada 20 a 30 s).

## Histórico de Modificações Recentes

- 24/12/2026 — fix: presença `available` ao conectar condicionada a `MARK_ONLINE_ON_CONNECT` (padrão `false`) para não suprimir notificações push no iPhone; pendente validar recebimento ao vivo em produção. Ver `../2026/12/semana-52/24122026_fix_push_iphone_presenca_whatsmeow.md`
- 11/12/2026 — fix: app state com `mismatching LTHash` no snapshot logo após o pareamento; a sessão pede a coleção ao celular (recuperação do WhatsApp Web) e faz full sync em erro de patch incremental. Ver `../2026/12/semana-50/11122026_fix_lthash_appstate.md`
- 11/12/2026 — cutover: rotas de conta em `/client` (as quatro P0 que faltavam: `getClassInfo`, `getState`, `getWWebVersion`, `setStatus`), teste de contrato P0 (`scripts/contract-p0.mjs`), remoção do Baileys e do servidor Node, Dockerfile/compose/PM2/CI para o binário e procedimento de produção em `deploy-producao.md`. Ver `../2026/12/semana-50/11122026_implementacao_cutover_whatsmeow.md`

- 11/12/2026 — conversas, contatos, grupos e canais; integração entre mensagens e chatstore (um publicador por webhook, rotas sem duplicata, fetchMessages com o serializador completo e com os envios da API); teste de cobertura das 149 rotas. Ver `../2026/12/semana-50/11122026_implementacao_whatsmeow_chats_contatos_grupos_canais.md`
- 11/12/2026 — núcleo do serviço Go: config, store SQLite, gerenciador de sessões, QR, pareamento por código, webhook, WebSocket, registro de rotas e rotas `/ping` e `/session/*`. Ver `../2026/12/semana-50/11122026_implementacao_whatsmeow_nucleo_go.md`
- 11/12/2026 — mensagens no serviço Go: serializador completo, webhooks de mensagem/ack/reação/edição/revogação/histórico, envio de todos os tipos, ações de `/message/*`, lido e digitando, download de mídia e tabela `wm_messages`. Ver `../2026/12/semana-50/11122026_implementacao_whatsmeow_mensagens_go.md`
