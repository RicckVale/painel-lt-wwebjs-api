# Módulo: Sessions (whatsmeow/internal/session)

## Visão Geral

Ciclo de vida das sessões WhatsApp: criação, QR, pareamento, parada, logout, reconexão, limpeza e restauração no boot.

Desde 11/12/2026 o motor é o **whatsmeow** (Go), serviço em `whatsmeow/` e único motor do repositório. O Baileys (`src/sessions.js`, `src/baileys/`) foi removido. O contrato HTTP e os webhooks não mudaram. Detalhes do serviço em `whatsmeow.md`, contrato em `whatsmeow-contrato.md` e deploy em `deploy-producao.md`.

## Armazenamento

- `<SESSIONS_PATH>/whatsmeow.db` (SQLite, driver sem CGO): o sqlstore do whatsmeow (um device por sessão), a tabela `session_map (session_id, jid, …)` que liga o `sessionId` do Floume ao device, e as tabelas de mensagens e conversas (`wm_messages`, `floume_chats`, `floume_messages`).
- `session_map` só ganha linha depois do pareamento (`PairSuccess`). Sessão que nunca pareou não sobrevive ao restart.
- `<SESSIONS_PATH>/baileys-<id>/` (Baileys) e `session-<id>/` (Chrome): **não são lidos nem apagados.** Ficam até o fim da estabilização para o rollback.

## Estados (`GET /session/status/:id`)

| Estado | Quando |
|---|---|
| `STARTING` | sem pareamento, conectando, ainda sem QR |
| `UNPAIRED` | QR disponível, ou sessão encerrada por logout ou bloqueio |
| `OPENING` | pareada, conectando ou reconectando |
| `CONNECTED` | pronta (`{success:true, state:"CONNECTED", message:"session_connected"}`) |
| `CONFLICT` | outra conexão assumiu a mesma credencial |

Sessão ausente: `{success:false, state:null, message:"session_not_found"}`. Qualquer estado fora de `CONNECTED`: `message:"session_not_connected"`. `GET /client/getState/:id` devolve o mesmo estado e responde 404 `session_not_found` quando a sessão não está em memória.

## Operações (`Manager`, `internal/session/manager.go`)

- **start**: responde na hora (`202 session_initialization_started`) e conecta em segundo plano. Sessão em memória responde `session_initialization_in_progress` ou `200 session_already_connected`. Sessão morta (logout, conflito, bloqueio) é descartada e recriada.
- **QR**: o primeiro vale 60 s e os seguintes 20 s. Cada troca publica o webhook `qr`. Quando a lista acaba, a sessão reconecta e gera outros, até parear ou ser encerrada. O texto é a URL `https://wa.me/settings/linked_devices#…`, que o `api/` trata como opaca.
- **Código de pareamento**: `POST /session/requestPairingCode/:id` espera o primeiro QR (até 20 s) e chama `PairPhone` com o perfil `Chrome (Mac OS)`.
- **stop / restart / SIGTERM**: desconectam sem logout. A credencial fica no banco e volta sem QR.
- **terminate**: sessão conectada faz `Logout` no WhatsApp. Se o logout falhar, nada é apagado e a rota responde 500 (`session_terminate_failed`). Sem sessão em memória, apaga só a credencial salva e responde `session_not_found_auth_removed`.
- **terminateInactive / terminateAll**: mesma regra do Node. Preserva conectadas, pareadas reconectando e credenciais pareadas sem sessão em memória.
- **restore**: com `AUTO_START_SESSIONS`, sobe no boot toda linha do `session_map`.
- **Reconexão**: usa a do whatsmeow (espera de `falhas × 2 s`, teto de 30 s). Depois de 3 falhas seguidas sai um `disconnected` `CONNECTION_LOST`, uma vez por queda.
- **Watchdog**: sessão pareada sem socket por duas rodadas de `BAILEYS_PROBE_INTERVAL_MS` reconecta. Sessão conectada sem mensagem nem recibo por `BAILEYS_INBOUND_SILENCE_MS` reinicia a conexão. Keep-alive sem resposta `BAILEYS_PROBE_MAX_FAILURES` vezes seguidas também reinicia.
- **Histórico**: mensagem de histórico só vira webhook `message` se o id for novo e estiver dentro de `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS`. O resto chega ao CRM pelo `fetchMessages`. Sem pareamento, não se pede histórico completo.

## Eventos de sessão

| Evento do whatsmeow | Webhook |
|---|---|
| `Connected` | `change_state` (`CONNECTED`), `authenticated`, `ready` |
| `LoggedOut` 401 | `disconnected` `LOGOUT` (device apagado; o próximo start gera QR) |
| `LoggedOut` 403/406, `TemporaryBan`, `ConnectFailure` não temporário | `auth_failure` + `disconnected` `FORBIDDEN` |
| `ClientOutdated` | `auth_failure` + `disconnected` `MULTIDEVICE_MISMATCH` |
| `StreamReplaced` | `disconnected` `CONFLICT` |

## Cutover e repareamento

As credenciais do Baileys não migram: no cutover, todos os números leem o QR de novo. O procedimento (backup, troca do PM2, repareamento, limite de 15 min do QR no `api/` e rollback por tag) está em `deploy-producao.md`.

## Legado: motor Baileys (removido em 11/12/2026)

Registro de como o motor anterior funcionava. O código está na tag de rollback (`pre-whatsmeow-AAAAMMDD`) e no histórico do git. Várias lições valem também para o whatsmeow: presença `available` para receber mensagens no aparelho companheiro, janela do webhook de histórico e watchdog de socket mudo.

### Visão Geral

Módulo responsável pelo ciclo de vida das sessões WhatsApp: criação, parada, logout, reconexão e limpeza.

Desde 24/11/2026 o motor é **Baileys** (`@whiskeysockets/baileys`, WebSocket direto com o WhatsApp), sem Chrome/Puppeteer. A camada `src/baileys/` expõe um `BaileysClient` com a mesma interface do `Client` do whatsapp-web.js. Por isso os controllers e o contrato HTTP/webhook usado pelo Floume continuam iguais.

### Estruturas de Dados

| Estrutura | Tipo | Finalidade |
|-----------|------|------------|
| `sessions` | `Map<sessionId, BaileysClient>` | Sessões em memória. A entrada nasce no `start`, antes de conectar. |
| `sessionLocks` | `Map<sessionId, boolean>` | Mutex por sessão para stop, restart e terminate concorrentes |
| `client.qr` | `string \| null` | Último QR emitido pelo `connection.update`, lido por `GET /session/qr/:id` |
| `client.store` | `SessionStore` | Chats, contatos, mensagens recentes e mapa LID → telefone, persistido em `floume-store.json` |

### Pastas

- `<SESSIONS_PATH>/baileys-<sessionId>/`: credencial do Baileys (`useMultiFileAuthState`: `creds.json` e chaves) e `floume-store.json`.
- `<SESSIONS_PATH>/session-<sessionId>/`: perfil Chrome/LocalAuth da versão antiga. **Não é lido nem apagado.** Não migra para o Baileys: a sessão precisa de QR novo.

### Funções Principais

#### `setupSession(sessionId)`

- Cria o `BaileysClient`, põe no `Map` na hora e roda `initialize()` em segundo plano (`useMultiFileAuthState` e depois `makeWASocket`). Não espera QR nem conexão.
- Se a sessão já existe e está viva, devolve `alreadyExists`. O controller responde `202 session_initialization_in_progress`, ou `200 session_already_connected` se já estiver conectada.
- Se a sessão existente está em estado terminal (logout, conflito, `forbidden`), ela é descartada e recriada.

#### `validateSession(sessionId)`

- Sessão ausente: `session_not_found`.
- Sessão conectada: `{ success: true, state: 'CONNECTED', message: 'session_connected' }`.
- Qualquer outro estado: `{ success: false, state, message: 'session_not_connected' }`. Os estados possíveis são:
  - `STARTING`: o adapter do Floume mapeia para INITIALIZING
  - `UNPAIRED`: aguardando QR
  - `OPENING`: reconectando
  - `CONFLICT`

#### `destroySession` (stop) / `reloadSession` (restart)

Encerram o socket sem logout. A credencial continua na pasta e o restart reconecta sem QR.

#### `deleteSession` (terminate)

Faz logout se a sessão estiver conectada, encerra o socket e remove **só** `baileys-<id>`.

#### `flushSessions(deleteOnlyInactive)`

- `terminateInactive` remove sessões não conectadas e pastas `baileys-*` órfãs que nunca parearam.
- Preserva a credencial de sessão pareada que está reconectando (`STARTING`/`OPENING`) e a de pasta pareada sem sessão em memória.
- `terminateAll` remove tudo.

#### `restoreSessions()`

No boot, sobe as pastas `baileys-*` com `creds.json` registrado. Pastas `session-*` só geram um aviso.

### Sincronização de histórico

- **Perfil sempre Chrome.** Todo socket sobe com o perfil de cliente web `Browsers.macOS('Chrome')`, que é o padrão da doc do Baileys (socket-config) e anuncia `webSubPlatform` WEB_BROWSER. O ramo que trocava para `Desktop` foi removido em 29/11.
- **`markOnlineOnConnect: true` (desde 06/12):** todo socket envia presença `available` no `open`; com `false` (`unavailable`), o WhatsApp deixa a notificação apenas no celular e o companion não recebe `messages.upsert` nem o histórico.
- **Recibo ativo e lote offline (`isOnline` e `offline_batch`, desde 08/12):** `_bindSocket` emite `connection.update { isOnline: true }` para `sendActiveReceipts` nascer ativo (sem zerar `lastInboundAt`), e escuta `CB:ib,,offline_preview` no `ws`. No `open`, se o preview não chegar em 5 s, o client envia `{ tag: 'ib', content: [{ tag: 'offline_batch', attrs: { count: '100' } }] }` uma vez via `sendNode` (se o preview já tiver chegado, não envia). O timer é cancelado no `close` e no `destroy`.
- **`syncFullHistory` (desde 29/11, à noite):** o socket do QR também pede `true` por padrão. O `requireFullSync` só entra no registro (`generateRegistrationNode`); o login depois do 515 não reenvia a flag. Com `false` no QR, o celular manda só a ponta (cerca de 15 mensagens nos chats ativos e 1 nos demais) e marca `accountSyncCounter`. `BAILEYS_SYNC_FULL_HISTORY=false` desliga no QR e na sessão já pareada.
- `shouldSyncHistoryMessage: () => true`: INITIAL_BOOTSTRAP, RECENT, ON_DEMAND e demais tipos são processados e trazem também o mapa LID → telefone.
- A regra fica em `client.socketSyncFullHistory()`: devolve `backgroundSync` em todo socket, pareado ou não. O valor vem de `BAILEYS_SYNC_FULL_HISTORY` (padrão `true`) ou de `setBackgroundSync`. O perfil continua Chrome, então `webSubPlatform` segue WEB_BROWSER.
- **Por que o Desktop saiu:** com `syncFullHistory: true` + `Desktop`, o Baileys se anuncia como app nativo (`webSubPlatform` DARWIN/WIN32).
  - Em 25/11, a primeira conexão caía com 428 antes do QR.
  - Depois, já com a primeira conexão sem histórico completo, o QR era lido e o 515 chegava, mas a **reconexão pós-QR** subia pareada com `syncFullHistory: true` + Desktop. O WhatsApp fechava com 428 "Connection Terminated" em loop e a sessão nunca chegava a `ready`.
- **Restart pós-QR (515):** reconecta na hora, sem contar como queda. O socket seguinte já tem `creds.me`, então pede o histórico, sempre com o perfil Chrome. É reconhecido por:
  - `statusCode` 515
  - `attrs.code` 515 no `stream:error` (`err.data`)
  - mensagem "restart required"
  - 428 que chega logo depois do `creds.update` com `me` (QR lido) e antes do primeiro `open`
- No QR, o Baileys preenche `creds.me`; `creds.registered` só vira `true` no código de pareamento. Por isso `isRegistered()` considera os dois.
- `messaging-history.set` entra numa fila assíncrona por sessão (blocos de 200 com `setImmediate`) e grava no store do `fetchMessages`, com upsert por id.
- Webhook `message` só para id novo e só até `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS` (900 s), porque o ingest trata esse webhook como ao vivo. A janela vale só para essa mensagem ao vivo. Quando `INITIAL_BOOTSTRAP`, `RECENT` ou `FULL` termina com `isLatest: true`, sai um único webhook `history_ready` com `{ syncType, isLatest, chats, messages }`. O CRM sincroniza por esse evento, com `historical: true`.
- **Ao vivo depois do stub:** um `messages.upsert` sem conteúdo (stub CIPHERTEXT, retry ainda sem payload) fica só no store e não emite `message`. O `notify` ou `append` seguinte, com o mesmo id e conteúdo, emite `message` uma vez. Repetir o mesmo conteúdo não emite de novo. O log `timed out waiting for message` é timeout de `query` (IQ) no Baileys, não o nó da mensagem. Se esse payload não volta, não há segundo upsert e o webhook não sai. Restart com `accountSyncCounter > 0` não preenche esse buraco.
- **Lote de sessão já pareada:** no `open` de uma sessão que já estava pareada (`creds.me` antes deste processo, ou reconexão), os blocos `INITIAL_BOOTSTRAP`/`RECENT`/`FULL` se juntam num lote. Com `isLatest: true`, o `history_ready` sai na hora. Sem ele, sai depois de `BAILEYS_HISTORY_READY_DEBOUNCE_MS` (5 s) sem bloco novo. É um único aviso por lote, com as contagens somadas e o `syncType` do último bloco. `ON_DEMAND` fica fora do lote e não emite `history_ready`. Na primeira conexão de uma sessão recém-pareada, só o `isLatest: true` avisa.
- No serviço Go (motor atual) o corpo aceita também `userInitiated` (bool): sem `true` a rota responde 200 `history_sync_skipped_not_user` sem pedir nada ao celular, e há teto por sessão de 1 pedido a cada 10 s e 20 por hora (`history_sync_cooldown`, `scope:"session"`). O texto a seguir descreve o legado Baileys.
- `POST /chat/syncHistory` e `POST /client/syncHistory` (`controllers/historySync.js`) chamam `fetchMessageHistory(count|50, chave da mensagem de menor messageTimestamp, messageTimestamp)` e esperam a resposta ON_DEMAND por até 15 s. Quando `body.latest === true`, usam um `id` novo que não está no store e `Math.floor(Date.now() / 1000)` em segundos (sem retornar `history_sync_waiting_initial`), com cooldown separado de 30 min (`historyLatestCooldown`) para buscar a página mais recente do celular sem bloquear nem ser bloqueado pelo pedido de mensagens antigas. A chave tem `remoteJid`, `id`, `fromMe` e, em grupo, `participant` quando existe. O waiter casa `@g.us`, `@lid` e `@s.whatsapp.net` do mesmo usuário. Resposta que chega depois do timeout entra no store desse chat. As respostas possíveis:
  - sucesso: `{ success, syncType, progress, isLatest }`
  - pedido aceito e resposta ainda não chegou: `{ success: true, syncType: 'ON_DEMAND', pending: true }`
  - chat em cooldown (já chamou `fetchMessageHistory` há menos de 30 min): `{ success: true, pending: false, reason: 'history_sync_cooldown' }`
  - sem mensagem guardada: `history_sync_waiting_initial`
  - desconectado: 422 `history_sync_not_connected`
- **`resyncAppState` com cooldown:** após `makeWASocket`, `sock.resyncAppState` é embrulhado em `_wrapResyncAppState`. Chamadas com `isInitialSync: true` seguem normais (connect); chamadas com `false` para uma collection já pedida há menos de 6 horas apenas logam `sessionId` e `collection`, sem chamar a original.
- `POST /client/setBackgroundSync/:sessionId { flag }` **existe e não é 501**. Ele só liga (`true`) ou desliga (`false`) o `syncFullHistory` das próximas conexões da sessão pareada, sem apagar o store. O padrão é ligado (`BAILEYS_SYNC_FULL_HISTORY`). O perfil é sempre Chrome.
- `fetchMessages`, se o store do chat tem menos mensagens que o `limit`, espera o `fetchMessageHistory` até `BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS` (15 s) e só então responde. Isso não depende de `syncFullHistory`. Sem mensagem antiga para usar de chave, devolve o que já tem, sem 500. `getProfilePicUrl` aceita `@c.us`, `@s.whatsapp.net` e `@lid`.

### Reconexão

O log de queda (`Conexão Baileys fechada; reconectando` ou `Conexão Baileys encerrada sem reconexão`) traz `code`, a `reason` (message do Boom/erro, sem credencial e sem QR) e o `syncFullHistory` do socket que caiu.


| Motivo do fechamento | Ação |
|---|---|
| `restartRequired` (515, logo após ler o QR) | reconecta na hora, sem webhook de queda |
| `loggedOut` (401) | webhook `disconnected` `LOGOUT`, remove a sessão do `Map` e apaga `baileys-<id>` (credencial revogada) |
| `connectionReplaced` (440) | webhook `disconnected` `CONFLICT`; o próximo `start` recria |
| `forbidden` (403) / `multideviceMismatch` (411) | `auth_failure` + `disconnected` |
| demais (queda de rede, timeout, 503) | backoff de 1s a 30s. Se já estava pareada: `change_state OPENING` e, depois de 3 falhas seguidas, um `disconnected` `CONNECTION_LOST` |

`stream:error` de ack de status (`<ack class="status"/>`, vindo a cada ~50 min) não é queda: o Baileys o trataria como `badSession` 500 e reconectaria, recomeçando o histórico. O client o ignora (só loga `stream:error de ack ignorado`); conflict, 401, 515, restart required e ack com `code` continuam pelo `end()` do Baileys.

#### Watchdog da sessão conectada (socket mudo)

Uma conexão TCP meio-aberta deixa o ws em OPEN sem que o Baileys emita `close`, e a sessão para de receber mensagens. No Baileys 7.0.0-rc14, o keep-alive (`startKeepAliveRequest`) só chama `end()` quando nenhum frame chega do servidor. Quando o ping estoura o timeout, ele só registra o erro em log.

- O socket sobe com `keepAliveIntervalMs`, `connectTimeoutMs` e `defaultQueryTimeoutMs` vindos do ambiente (padrões 30 s, 60 s e 60 s). No `open`, liga o keep-alive TCP do socket do ws, quando existe.
- Com a sessão em `CONNECTED`, a cada `BAILEYS_PROBE_INTERVAL_MS` (90 s; 0 desliga) o watchdog confere `ws.isOpen` e manda o mesmo ping de aplicação do keep-alive (`iq` `w:p`/`ping` via `sock.query`), com timeout de `BAILEYS_PROBE_TIMEOUT_MS` (20 s).
- A cada ping bem-sucedido, o watchdog reenvia `sock.sendPresenceUpdate('available')` (com o mesmo timeout do ping), porque o WhatsApp para de entregar mensagens no aparelho companheiro quando a presença expira, mesmo com o socket aberto. Se esse envio falhar, apenas registra `warn` sem contar falha de ping, sem derrubar o socket e sem zerar o relógio de silêncio.
- Depois de `BAILEYS_PROBE_MAX_FAILURES` falhas seguidas (2), chama `sock.end()` com código 408, e a reconexão segue pelo `_onClose`/`_scheduleReconnect` de sempre. Se `end()` não emitir `close` dentro do timeout, o próprio watchdog chama `_onClose` com 408 e larga o socket antigo. Uma falha isolada não reconecta, e um sucesso zera só a contagem de ping. Ping que responde não prova que mensagem chega.
- Relógio de silêncio de mensagem: no `connection open` começa a contar. Cada `messages.upsert` ou `messages.update` zera. `messaging-history.set` não zera. Se passar `BAILEYS_INBOUND_SILENCE_MS` (padrão 2 h; 0 desliga) sem esses eventos, o mesmo `_dropUnresponsiveSocket` encerra com 408 e reconecta, sem logout. A checagem ocorre no tick do ping, então `BAILEYS_PROBE_INTERVAL_MS=0` desliga os dois. O log traz `sessionId`, `lastInboundEvent` e `reason` (`silence` ou `ping`). Instância quieta de verdade reconecta a cada teto, sem desparear: mensagem perdida nesse buraco não volta no histórico.
- O timer não usa `unref`. Ele é limpo no `close`, no `_connect` e no `destroy`.
- **Período offline:** a sessão pareada pede o histórico ao celular (`syncFullHistory`). O lote de blocos após o `open` vira um único `history_ready` (ver "Lote de sessão já pareada" em Sincronização de histórico), e o CRM puxa o buraco pelo `fetchMessages`. O teto de 900 s do webhook `message` não muda.

### Rotas sem equivalente no Baileys

Respondem `501` com `{ success: false, error: 'not_supported_by_baileys', message: 'not_supported_by_baileys' }`:

- screenshot de página, `openChatWindow*`
- `runMethod` (continua bloqueado)
- etiquetas e canais
- `getCommonGroups`, `getCountryCode`, `getFormattedNumber`, `getContactDeviceCount`
- `setAutoDownload*`, `resetState`
- `message.getInfo`, `getOrder`, `getPayment`, `getReactions`, `getPollVotes`

O mapeamento acontece em `utils.sendErrorResponse`: a message `not_supported_by_baileys` vira status 501.

### Graceful Shutdown (server.js)

`SIGTERM`/`SIGINT`, enviados pelo PM2 no restart, chamam `destroyAllSessions()`. Ele encerra cada socket sem logout e grava o store. A limpeza de Chrome órfão no boot (`browserOrphans.js`) continua ativa só para processos deixados pela versão antiga.

## Histórico de Modificações Recentes

- 11/12/2026 — pedidos de histórico ao celular só por ação explícita: `FetchMessages` só lê o banco, `/chat/syncHistory` exige `userInitiated:true` (senão responde `history_sync_skipped_not_user`), teto por sessão de 1 pedido a cada 10 s e 20 por hora, e mídia 403/404/410 fica em cache negativo por 6 h. Ver `../2026/12/semana-50/11122026_fix_pedidos_celular_whatsmeow.md`

- 11/12/2026 — cutover para o whatsmeow: o Baileys sai do repositório, o serviço Go vira o único motor (PM2 `crm-wwebjs-api` aponta para o binário) e este documento passa a descrever as sessões do Go. O conteúdo do Baileys foi para "Legado". Ver `../2026/12/semana-50/11122026_implementacao_cutover_whatsmeow.md` e `deploy-producao.md`

- 11/12/2026 — núcleo do serviço Go sobre whatsmeow em `whatsmeow/` (sessões, QR, pareamento por código, webhooks, WebSocket, rotas `/session/*`); o motor de produção continua sendo o Baileys até o cutover. Doc técnico em `whatsmeow.md`. Ver `../2026/12/semana-50/11122026_implementacao_whatsmeow_nucleo_go.md`

- 11/12/2026 — plano e contrato da migração do Baileys para whatsmeow (Go): rotas, eventos, mapeamento e layout em `../2026/12/semana-50/11122026_plano_migracao_whatsmeow.md`; contrato completo em `whatsmeow-contrato.md`. Nenhum código alterado.

- 09/12/2026 — `_guardStatusAckStreamError` passa a ignorar `CB:xmlstreamend` numa janela de 1 s após `stream:error` de ack inofensivo quando `ws.isOpen !== false`, evitando quedas `428` a cada ~50 min; com `ws` fechado ou fora da janela, segue para `end()`. Ver `../2026/12/semana-50/09122026_fix_xmlstreamend_apos_ack_status_baileys.md`

- 09/12/2026 — `open` no Baileys aguarda `creds.me.name` (via `creds.update` ou retry curto de 2 s até 30 s) para enviar `sendPresenceUpdate('available')` uma vez por socket antes de liberar o fallback `offline_batch`. Ver `../2026/12/semana-50/09122026_fix_presenca_inicial_me_name_baileys.md`

- 08/12/2026 — `syncHistory` passa a aceitar `latest: true` (id novo e timestamp atual em segundos, com cooldown próprio de 30 min) para puxar a página mais recente do celular antes do `fetchMessages`. Ver `../2026/12/semana-49/08122026_fix_pagina_recente_baileys.md`
- 08/12/2026 — `_bindSocket` emite `{ isOnline: true }` para recibo ativo e arma fallback de 5 s no `open` para enviar `ib/offline_batch` (`count: 100`) se `CB:ib,,offline_preview` não chegar. Ver `../2026/12/semana-49/08122026_fix_lote_offline_baileys.md`
- 08/12/2026 — watchdog reenvia `sendPresenceUpdate('available')` a cada ping `w:p` bem-sucedido para evitar que o WhatsApp pare de entregar mensagens ao companheiro quando a presença expira. Ver `../2026/12/semana-49/08122026_fix_presenca_baileys.md`
- 07/12/2026 — cooldown de 6 h por collection em `resyncAppState(..., false)` e de 30 min por chat em `syncHistory` (`fetchMessageHistory`) para evitar notificações repetidas de sincronização no celular. Ver `../2026/12/semana-49/07122026_fix_cooldown_sync_baileys.md`
- 06/12/2026 — `markOnlineOnConnect: true` no `_connect` para enviar presença `available` no `open` e receber mensagens/histórico na API além da notificação no celular. Ver `../2026/12/semana-49/06122026_fix_mark_online_on_connect_baileys.md`
- 06/12/2026 — `stream:error` cujo único filho é `ack` (`class=status` ou `type=media`, sem `code`) só é logado e não derruba a sessão: o `ws` troca o listener `CB:stream:error` do Baileys por um nosso, e os demais stream:error seguem os handlers originais. Ver `../2026/12/semana-49/06122026_fix_stream_error_ack_baileys.md`
- 06/12/2026 — o `notify` seguinte a um stub sem conteúdo passa a emitir o webhook `message` uma vez. O log `timed out waiting for message` é timeout de IQ, não o nó ao vivo. Ver `../2026/12/semana-49/06122026_fix_mensagem_ao_vivo_baileys.md`
- 06/12/2026 — sessão CONNECTED que responde ping e mesmo assim não recebe mensagem cai com 408 depois de `BAILEYS_INBOUND_SILENCE_MS` (padrão 2 h) e reconecta sem logout. Ver `../2026/12/semana-49/06122026_fix_silencio_mensagem_baileys.md`
- 29/11/2026 — o QR também pede `syncFullHistory`, porque o histórico completo só é combinado no registro. Ver `../2026/11/semana-48/29112026_fix_historico_qr_baileys.md`
- Terminate sem sessão em memória (`session_not_found`) ainda remove só a pasta `baileys-<id>` daquele id e responde `session_not_found_auth_removed`, para o start seguinte gerar QR novo (botão Desconectar do CRM). Ver o log do api `29112026_fix_desconectar_instancia_wwebjs.md` (semana-48)
- Buraco de mensagens depois da queda: a sessão pareada passa a pedir `syncFullHistory` (sempre com perfil Chrome, sem Desktop), e os blocos de histórico após o `open` saem num único `history_ready` (`isLatest` ou 5 s sem bloco novo). Ver `../2026/11/semana-48/29112026_fix_baileys_socket_zumbi.md` (seção "Complemento: o celular não mandava o período offline")
- Socket zumbi: watchdog com ping `w:p` derruba a conexão muda depois de 2 falhas seguidas e reconecta sozinho, o keep-alive e os timeouts vêm do ambiente, e o primeiro bloco de histórico após a reconexão emite `history_ready`. Ver `../2026/11/semana-48/29112026_fix_baileys_socket_zumbi.md`
- Subida da conversa: a chave do `fetchMessageHistory` é a mensagem mais antiga, e o ON_DEMAND de grupo casa JID equivalente (inclusive depois do timeout). Ver `../2026/11/semana-48/24112026_implementacao_baileys.md` (seção "Subida da conversa")
- Inbox ao conectar: `fetchMessages` espera o histórico sob demanda, e o fim de `INITIAL_BOOTSTRAP`/`RECENT`/`FULL` emite um único `history_ready`. Ver `../2026/11/semana-48/24112026_implementacao_baileys.md` (seção "Inbox ao conectar")
- Conexão não completava depois do QR (428 em loop na reconexão pós-515 com `syncFullHistory` + Desktop). O padrão passou a ser histórico sob demanda: `syncFullHistory` false, perfil `macOS('Chrome')` e restart 515 robusto. Ver `../2026/11/semana-48/24112026_implementacao_baileys.md` (seção "Correção 2")
- QR não saía em produção (428 antes do QR): primeira conexão sem `syncFullHistory`, `setBackgroundSync` fora da lista 501 e `reason` no log de queda. Ver `../2026/11/semana-48/24112026_implementacao_baileys.md` (seção "Correção 25/11")
- Sincronização de histórico completa (messaging-history.set) e syncHistory sob demanda: `../2026/11/semana-48/24112026_implementacao_baileys.md` (seção "Complemento")
- Troca do motor whatsapp-web.js/Chrome por Baileys, start 202 sem `pupPage`, QR novo obrigatório e rotas 501: `../2026/11/semana-48/24112026_implementacao_baileys.md`
- Para detalhes sobre a correção de sessões Chrome infinitas e graceful shutdown, veja: `../23022026_fix_sessoes_chrome_infinitas.md`
