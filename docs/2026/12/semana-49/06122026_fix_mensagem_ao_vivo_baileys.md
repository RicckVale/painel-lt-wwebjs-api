# Fix: notify seguinte ao stub do Baileys não virava webhook message

**Data:** 06/12/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`)

## Problema

Mensagem nova no celular, com a sessão Baileys já conectada, não aparecia no webhook `message` (e portanto no CRM) até outro restart. O restart no Baileys 7, com `accountSyncCounter > 0`, não reenvia o buraco: só baixa o bloco que ainda vem. O relógio de silêncio de 2 h também não recoloca o canal ao vivo; ele só derruba a sessão parada.

O log `timed out waiting for message` é o `waitForMessage` de um `query` (IQ) em `node_modules/@whiskeysockets/baileys/lib/Socket/socket.js`. A resposta daquele id não chega dentro de `defaultQueryTimeoutMs`; a função devolve `undefined` e segue. Não é o nó `CB:message` e o client não deixa de dar ack nem de mandar o receipt de retry — isso continua dentro do Baileys.

Quando a decriptação falha, o Baileys emite um `messages.upsert` sem conteúdo (stub CIPHERTEXT) e pede o payload de novo. O client gravava esse stub. O `notify` seguinte, com o mesmo id e o texto, era tratado como duplicata e não emitia `message`. Se o payload não volta, não há segundo upsert: não dá para inventar a mensagem, e mudar `syncFullHistory` ou o QR não cria esse nó.

## O que mudou

- `messages.upsert` `notify` ou `append` de entrada, com conteúdo e id novo, continua emitindo `message` uma vez (e `message_create`).
- Stub sem conteúdo só entra no store. Não emite webhook.
- O upsert seguinte do mesmo id, agora com conteúdo, emite `message` uma vez. Repetir o mesmo conteúdo não emite de novo.
- `syncFullHistory`, perfil do navegador, QR, relógio de silêncio e ping `w:p` ficaram como estavam.

## API e banco

Nenhuma rota, tabela ou variável nova.

## Validação

`npx jest tests/baileys.test.js --maxWorkers=2` no wwebjs: 60 testes passando. O caso novo cobre: stub sem conteúdo não emite; o `notify` seguinte com o mesmo id emite `message` uma vez; o terceiro upsert igual não emite de novo. Não houve sessão real nem restart de produção.
