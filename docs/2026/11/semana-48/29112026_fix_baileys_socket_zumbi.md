# Fix: sessão Baileys parava de receber mensagens sem cair (socket zumbi)

**Data:** 29/11/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`, `src/config.js`, `src/sessions.js`)  
**Impacto:** alto. A instância conectada volta a receber mensagens sozinha, sem reinício do PM2 de madrugada, e o período offline entra no CRM como histórico.

## Problema

Em produção, a sessão `baileys-f28787ad-…` (processo no ar desde 25/11) ficou em `CONNECTED` e parou de receber mensagens, sem nenhum webhook de queda. As mensagens de 26 a 29/11 não entraram no CRM.

## Causa

- A conexão TCP ficou meio-aberta: o ws continua em OPEN e o Baileys não emite `connection.update` `close`. O `_onClose`/`_scheduleReconnect` só rodam com `close`, então nada reconectava.
- O keep-alive do Baileys 7.0.0-rc14 (`startKeepAliveRequest` em `lib/Socket/socket.js`) só chama `end()` quando nenhum frame chega há mais de `keepAliveIntervalMs + 5 s`. Quando o ping `w:p` estoura o timeout, ele só registra `error in sending keep alive` e segue.
- O `makeWASocket` não recebia `keepAliveIntervalMs` nem `defaultQueryTimeoutMs`.
- Mesmo quando a sessão reconectava, o buraco recente chega em blocos `RECENT`/`INITIAL_BOOTSTRAP` que podem vir sem `isLatest: true`. Sem `history_ready`, o CRM não puxava esse período. O webhook `message` não serve para isso: ele vale só até 900 s, porque o ingest trata `message` como ao vivo (chatbot, notificação, lead scoring).

## O que mudou

- **Configuração por ambiente** (`src/config.js`, repassada em `src/sessions.js`):

  | Variável | Padrão | Uso |
  |---|---|---|
  | `BAILEYS_KEEP_ALIVE_INTERVAL_MS` | 30000 | `keepAliveIntervalMs` do socket e keep-alive TCP |
  | `BAILEYS_CONNECT_TIMEOUT_MS` | 60000 | `connectTimeoutMs` |
  | `BAILEYS_DEFAULT_QUERY_TIMEOUT_MS` | 60000 | `defaultQueryTimeoutMs` |
  | `BAILEYS_PROBE_INTERVAL_MS` | 90000 | intervalo do watchdog (0 desliga) |
  | `BAILEYS_PROBE_TIMEOUT_MS` | 20000 | timeout do ping do watchdog |
  | `BAILEYS_PROBE_MAX_FAILURES` | 2 | falhas seguidas para derrubar o socket |

- **Watchdog** (`BaileysClient._startWatchdog`/`_probe`/`_dropUnresponsiveSocket`):
  - Só roda com a sessão em `CONNECTED`. A cada intervalo, confere `ws.isOpen` e manda o mesmo ping de aplicação do keep-alive (`iq` `w:p`/`ping` via `sock.query`, com o timeout configurado). Silêncio de mensagem não conta como queda.
  - Duas falhas seguidas chamam `sock.end()` com código 408. O `close` cai no `_onClose`/`_scheduleReconnect` que já existia (backoff, `CONNECTION_LOST` depois de 3 falhas).
  - Se `end()` não emitir `close` dentro do timeout, o watchdog chama `_onClose` com 408 e larga o socket antigo, e um `close` atrasado dele é ignorado.
  - Uma falha isolada não reconecta, e um sucesso zera a contagem. O timer não usa `unref` e é limpo no `close`, no `_connect` e no `destroy`.
  - No `open`, liga o `setKeepAlive` do socket TCP do ws com o intervalo do keep-alive.
- **Histórico após reconexão** (`_processHistory`): se a sessão já tinha conectado antes, o primeiro bloco `INITIAL_BOOTSTRAP`, `RECENT` ou `FULL` emite um único `history_ready` (com `isLatest` real do bloco). A API (`handleHistoryReady` → `syncInboxFromHistory`) puxa o período offline pelo `fetchMessages`, como histórico. Também continua saindo `history_ready` quando o bloco termina com `isLatest: true`.

## O que não mudou (de propósito)

- `syncFullHistory` false e o perfil `macOS('Chrome')`. Desktop com `syncFullHistory` true causa 428.
- O teto de 900 s (`BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS`) do webhook `message`/`message_create`. Mensagem antiga do histórico continua sem virar webhook.
- `ON_DEMAND` continua sem `history_ready`.
- O timer de `_scheduleReconnect` (com `unref`), a API, o web e o admin.

## Como conferir

- `npm test` no wwebjs: 59 testes verdes. Os casos novos estão em `tests/baileys.test.js`:
  - "Watchdog do socket conectado": uma falha não reconecta; duas falhas encerram com 408 e agendam a reconexão (com e sem `close` emitido pelo `end()`); o `destroy` limpa o timer; o socket recebe os timeouts do ambiente.
  - "após reconexão, o primeiro RECENT…": um único `history_ready`, sem webhook `message` para mensagem com mais de 900 s, e a mensagem gravada no store.
- Em produção, depois do deploy: num socket mudo aparecem os logs `Ping do watchdog Baileys falhou` (2x) e `Socket Baileys sem resposta: encerrando para reconectar`, depois `ready` e um `history_ready` com `syncType` `RECENT`/`INITIAL_BOOTSTRAP`.

## Complemento: o celular não mandava o período offline (29/11, tarde)

### Problema

Com o watchdog em produção (commit `9bf1861`), a sessão `f28787ad` voltou a `CONNECTED` às 13:22. Mesmo assim, a mensagem mais nova do `floume-store.json` (16.446 mensagens em 391 chats) continuou sendo de 25/11 15:09 UTC. O CRM não era o filtro: o celular não entregou o buraco.

### Causa

- `socketSyncFullHistory()` só ligava com `backgroundSync`, que só era `true` com `BAILEYS_SYNC_FULL_HISTORY=true`. Em produção essa env não está definida, então o socket pareado não pedia histórico ao celular. O `fetchMessageHistory` só busca o passado e não preenche de 25/11 em diante.
- O `history_ready` pós-reconexão só armava com `connectedOnce` (não valia para o restart do processo). Também disparava no primeiro bloco e esquecia os seguintes.

### O que mudou

- **`syncFullHistory`:**
  - A sessão sem `creds.me` continua com `false`, para o QR não cair em 428.
  - A sessão pareada pede `true` por padrão. `BAILEYS_SYNC_FULL_HISTORY=false` continua desligando.
  - O perfil é sempre `Browsers.macOS('Chrome')`; o ramo que trocava para `Desktop` foi apagado. O 428 antigo vinha de `true` + Desktop (app nativo), não do histórico sozinho.
- **Lote de histórico** (`_collectHistoryReady`/`_flushHistoryBatch`):
  - No `open` de uma sessão que já estava pareada (`creds.me` antes deste processo, ou reconexão), os blocos `INITIAL_BOOTSTRAP`/`RECENT`/`FULL` se juntam.
  - Com `isLatest: true`, emite na hora. Sem ele, emite depois de `BAILEYS_HISTORY_READY_DEBOUNCE_MS` (padrão 5000) sem bloco novo.
  - É um único `history_ready` por lote, com as contagens somadas. Ele substitui o "primeiro bloco emite" da entrada anterior.
  - `ON_DEMAND` fica de fora. Mensagem com mais de 900 s continua sem webhook `message`.
- `src/sessions.js` repassa `historyReadyDebounceMs` ao client, ao lado das outras opções.

### Como conferir

- `npm test` no wwebjs: 60 testes verdes. Os testes cobrem:
  - pareada nasce com `syncFullHistory` true e Chrome;
  - sem parear fica false;
  - a opção false desliga;
  - o 515 pós-QR reconecta com Chrome;
  - dois `RECENT` após reconexão geram um só `history_ready` depois do intervalo;
  - sessão pareada ao subir o processo junta os blocos até `isLatest`;
  - mensagem antiga não vira webhook `message`.
- Em produção, depois do deploy e do restart: o log não deve ter 428 depois do `open`. Deve sair um `history_ready` e o store deve ganhar mensagens de 25/11 em diante.

### Risco a acompanhar

- O socket logo após a leitura do QR (restart 515) agora sobe com `syncFullHistory: true` + Chrome. Antes era false. Se aparecer 428 em loop logo após um QR novo, use `BAILEYS_SYNC_FULL_HISTORY=false` como contorno.
- O `.env.example` ainda traz `BAILEYS_SYNC_FULL_HISTORY=FALSE`. Instalação que copiar esse arquivo fica sem histórico.
