# Fix: ack de status (stream:error) derrubava a sessão Baileys a cada ~50 min

**Data:** 06/12/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`)

## Problema

Em produção, a cada ~50 min o Baileys logava `stream errored out` com `reasonNode` `ack` (`class=status`, `type=media`). O `socket.js` do Baileys chama `end()` em todo `CB:stream:error`, e `getErrorCodeFromStreamError` sem `attrs.code` cai em `badSession` (500). O nosso `_onClose` trata 500 como queda recuperável: reconectava, o `open` zerava `reconnectAttempts` e a sessão nunca chegava ao `disconnected CONNECTION_LOST`. Para o dono: o histórico recomeçava (não sincronizava) e a instância também não aparecia como desconectada.

## O que mudou

- `_connect` chama `_guardStatusAckStreamError(sock)` logo depois de `makeWASocket`: guarda os listeners de `CB:stream:error` do `ws`, remove-os e instala um só nosso.
- Se o nó não tem `attrs.code` e o único filho é `<ack>` com `class="status"` ou `type="media"`, só loga (`stream:error de ack ignorado`, com `sessionId`, `ackClass`, `ackType`). Não chama `end()`: o estado segue `CONNECTED`, sem reconexão.
- Qualquer outro `stream:error` (conflict, 401, 515, restart required, ack com código ou misturado com outro filho) chama os handlers originais do Baileys, com o mesmo resultado de antes.
- Sem mudança em `syncFullHistory`, perfil do browser, QR, relógio de silêncio nem ping `w:p`.

## Validação

`npx jest tests/baileys.test.js --maxWorkers=2`: 65 testes passando. Cobertos: ack `class=status` e `type=media` não chamam `end()`, não agendam reconexão e mantêm `CONNECTED`; `conflict`, `code=515` e ack misturado com outro filho chamam `end()`; stream:error real que fecha o socket reconecta como antes.

## Pendente

A produção (pm2 `crm-wwebjs-api`) só recebe isto depois do deploy; não foi reiniciada nesta tarefa.
