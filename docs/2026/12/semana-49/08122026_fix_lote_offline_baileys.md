# Fix: `isOnline: true` no bind e fallback `offline_batch` quando `CB:ib,,offline_preview` não chega

**Data:** 08/12/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`)

## Problema

Em produção, após conectar ou reiniciar, a sessão Baileys recebia apenas o lote inicial dos primeiros 30 segundos (quando o buffer estourava com `Buffer timeout reached, auto-flushing`) e depois parava de receber mensagens ao vivo do WhatsApp. No Baileys, o pedido do lote offline só é enviado quando o nó `CB:ib,,offline_preview` chega, e `sendActiveReceipts` começa `false` até a primeira atualização de presença `available` emitir `connection.update { isOnline: true }`, fazendo os recibos saírem como `inactive`.

## O que mudou

- Em `src/baileys/client.js` (`_bindSocket`):
  - Emite `connection.update` com `{ isOnline: true }` no `sock.ev` logo ao vincular o socket, para `sendActiveReceipts` nascer ativo sem zerar `lastInboundAt`.
  - Escuta `CB:ib,,offline_preview` no `sock.ws` para registrar que o preview chegou e cancelar o timer de fallback.
- Em `src/baileys/client.js` (`_onConnectionUpdate` / `_scheduleOfflineBatchFallback`):
  - No `connection === 'open'`, arma um timer de 5 segundos (`offlineBatchFallbackMs`, padrão `5000`). Se `CB:ib,,offline_preview` não tiver chegado, o socket ainda for o atual e `sock.sendNode` existir, envia uma vez `{ tag: 'ib', attrs: {}, content: [{ tag: 'offline_batch', attrs: { count: '100' } }] }` e registra `warn` com `sessionId`. Falha em `sendNode` só registra `warn`, sem derrubar o socket. O timer é cancelado em `close`, `_onClose`, `_connect` e `destroy`.
- Em `tests/baileys.test.js`: adicionados 3 testes cobrindo a emissão de `{ isOnline: true }`, o envio de `offline_batch` sem preview (e tolerância a erro de `sendNode`) e a omissão do envio quando `CB:ib,,offline_preview` chega antes do timer.

## Validação

`npx jest tests/baileys.test.js --maxWorkers=2`: 72 testes passando.

## Pendente

A produção (`crm-wwebjs-api`) só recebe isto depois do deploy; não foi reiniciada nesta tarefa.
