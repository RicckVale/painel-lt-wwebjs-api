# Fix: `syncHistory` com `latest: true` para sincronizar a página mais recente do celular

**Data:** 08/12/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`, `src/controllers/historySync.js`)

## Problema

Em chats cujo store local do Baileys já tinha mensagens antigas (mas estava atrás do celular), o inbox do Floume não exibia as mensagens mais recentes: `syncHistory` só pedia mensagens anteriores à mais antiga guardada (ou devolvia `history_sync_waiting_initial` sem âncora), e `fetchMessages` só acionava `syncHistory` quando o store tinha menos itens que `limit`.

## O que mudou

- Em `wwebjs/src/baileys/client.js` (`BaileysClient.syncHistory`):
  - Aceita `options.latest === true`. Nesse modo, não busca a mensagem mais antiga e não devolve `history_sync_waiting_initial`.
  - Chama `sock.fetchMessageHistory` com `count`, chave `{ remoteJid: toBaileysJid(chatId), fromMe: false, id }` com um `id` novo que não está no store, e timestamp `Math.floor(Date.now() / 1000)` em segundos.
  - Usa mapa de cooldown separado (`historyLatestCooldown`, 30 min por chat canônico) para não bloquear nem ser bloqueado pelo pedido de mensagens antigas (`historySyncCooldown`).
  - Sem `latest`, o comportamento permanece inalterado.
- Em `wwebjs/src/controllers/historySync.js`: lê `body.latest` e repassa `latest: latest === true` para `client.syncHistory`.
- Em `api/src/wwebjs/wwebjs-adapter.service.ts`: `syncChatHistory` aceita `{ count, latest }` e envia `{ chatId, count?, latest: true }` para `POST /chat/syncHistory` e fallback `POST /client/syncHistory`.
- Em `api/src/wwebjs/wwebjs-sync.service.ts`: `syncMessagesForChat` chama `syncChatHistory(instanceId, candidateChatId, { count: safeLimit, latest: true })` antes de `fetchMessages`, trazendo mensagens mais novas para o store e promovendo como histórico (sem emitir webhook `message`).
- Em `wwebjs/tests/baileys.test.js`: adicionado teste de `syncHistory` com `latest: true` e cooldown separado.

## Validação

- `cd wwebjs && npx jest tests/baileys.test.js --maxWorkers=2`: 73 testes passando.
- `cd api && npm run typecheck` e testes unitários `wwebjs-history-scroll.spec.ts`, `wwebjs-history-ready.spec.ts`, `wwebjs-disconnect.spec.ts`: executados após as alterações.

## Pendente

A produção (`crm-wwebjs-api` e `crm-chat-backend`) só recebe isto depois do deploy; não foi reiniciada nesta tarefa.
