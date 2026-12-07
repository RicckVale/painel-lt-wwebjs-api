# Fix: cooldown em `resyncAppState` e `syncHistory` para evitar notificações repetidas no celular

**Data:** 07/12/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`)

## Problema

O celular exibia notificação de sincronização repetidamente. No Baileys, avisos `server_sync` ou `blocked on missing key` chamavam `resyncAppState([name], false)` a cada ~10 minutos (o controle de tentativas do Baileys é local da função). Além disso, `fetchMessages` com store menor que `limit` chamava `syncHistory` (`fetchMessageHistory`) repetidamente para o mesmo chat sempre que o CRM listava mensagens.

## O que mudou

- Em `src/baileys/client.js` (`_wrapResyncAppState` chamado após `makeWASocket` em `_connect`):
  - Chamadas com `isInitialSync: true` seguem normalmente.
  - Chamadas com `isInitialSync: false` têm cooldown de 6 horas por collection (`resyncAppStateCooldown` no `BaileysClient`); a primeira passa e repetições dentro da janela apenas registram log com `sessionId` e `collection`, sem chamar a implementação original.
- Em `src/baileys/client.js` (`syncHistory`):
  - Se o chat canônico já chamou `fetchMessageHistory` nos últimos 30 minutos (`historySyncCooldown`), não chama de novo e retorna `{ success: true, pending: false, reason: 'history_sync_cooldown', message: 'history_sync_cooldown' }`. O primeiro pedido do chat segue igual.
- Em `tests/baileys.test.js`: adicionados testes cobrindo ambos os cooldowns (6h no `resyncAppState` e 30 min no `syncHistory`).
- Sem mudança em `markOnlineOnConnect`, `syncFullHistory`, QR, guard de ack de status, relógio de silêncio, `api/` nem `web/`.

## Validação

`npx jest tests/baileys.test.js --maxWorkers=2`: 68 testes passando.

## Pendente

A produção (pm2 `crm-wwebjs-api`) só recebe isto depois do deploy; não foi reiniciada nesta tarefa.
