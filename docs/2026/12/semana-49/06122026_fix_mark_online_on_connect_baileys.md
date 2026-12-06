# Fix: `markOnlineOnConnect: true` para receber mensagens ao vivo e histórico após o open

**Data:** 06/12/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`)

## Problema

Ao parear ou conectar uma sessão Baileys, a notificação da mensagem chegava no celular, mas a mensagem não chegava no webhook `message` nem no `fetchMessages` / `syncHistory` da API. O socket subia com `markOnlineOnConnect: false`, fazendo o Baileys enviar presença `unavailable` no `connection open`. Com o aparelho marcado como indisponível, o WhatsApp mantinha a entrega apenas no telefone.

## O que mudou

- Em `src/baileys/client.js` (`_connect`), `socketOptions.markOnlineOnConnect` passou de `false` para `true`, para o Baileys enviar presença `available` no `open`.
- Em `tests/baileys.test.js`, adicionado teste garantindo que o socket nasce com `markOnlineOnConnect: true` tanto na sessão nova quanto na pareada.
- Sem mudança em `syncFullHistory`, perfil do browser, QR, relógio de silêncio nem guard de `stream:error` de ack.

## Validação

`npx jest tests/baileys.test.js --maxWorkers=2`: 66 testes passando.

## Pendente

A produção (pm2 `crm-wwebjs-api`) só recebe isto depois do deploy; não foi reiniciada nesta tarefa.
