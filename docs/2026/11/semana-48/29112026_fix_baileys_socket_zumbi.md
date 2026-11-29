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
