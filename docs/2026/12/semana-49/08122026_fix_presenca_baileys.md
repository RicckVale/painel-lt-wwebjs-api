# Fix: reenvio de presença `available` a cada ping bem-sucedido do watchdog Baileys

**Data:** 08/12/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`)

## Problema

Em produção, a sessão Baileys permanecia `CONNECTED` e respondendo ao ping `w:p`, mas parava de receber mensagens ao vivo (`messages.upsert`). A presença `available` era enviada apenas uma vez no `connection.open` (`markOnlineOnConnect: true`); quando a presença expirava no servidor do WhatsApp, ele deixava de empurrar mensagens para o aparelho companheiro mesmo com o WebSocket aberto.

## O que mudou

- Em `src/baileys/client.js` (`_probe`), no ramo em que o ping `w:p` tem sucesso (`!failure`), o watchdog passa a chamar `sock.sendPresenceUpdate('available')` com o mesmo timeout do ping (`withTimeout`), caso a função exista.
- Se o envio de presença falhar, registra apenas `logger.warn` com `sessionId` e a mensagem curta; não incrementa `probeFailures`, não derruba o socket e não altera `lastInboundAt` nem `lastInboundEvent`.
- Quando o ping falha, o fluxo segue o caminho anterior, sem enviar presença.
- Em `tests/baileys.test.js`, adicionado teste no bloco do watchdog cobrindo o envio de `'available'` sem `jid` no ping ok, ausência de presença quando o ping falha e tolerância a erro no `sendPresenceUpdate`.

## Validação

`npx jest tests/baileys.test.js --maxWorkers=2`: 69 testes passando.

## Pendente

A produção (`crm-wwebjs-api`) só recebe isto depois do deploy; não foi reiniciada nesta tarefa.
