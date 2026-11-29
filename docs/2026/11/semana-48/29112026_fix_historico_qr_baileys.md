# Histórico curto depois de ler o QR

## Problema

Depois de desconectar e ler o QR de novo, o store da instância `f28787ad-6fc7-4f78-a2da-1a5cbcc3900b` ficou com 858 mensagens em 389 conversas. 354 conversas tinham uma mensagem e 34 pararam em 15. A mais nova era 29/11/2026 15:36 (horário de Brasília). A credencial já estava com `accountSyncCounter` 1.

O Baileys só manda `requireFullSync` no registro, no socket que mostra o QR. Esse socket subia com `syncFullHistory: false`. O login depois do 515 pede a flag, mas o WhatsApp não reabre o histórico: o celular já marcou a sincronização como feita e entrega só a ponta.

## O que mudou

`socketSyncFullHistory()` devolve o mesmo valor no QR e na sessão pareada (`BAILEYS_SYNC_FULL_HISTORY`, padrão `true`). O perfil continua `Browsers.macOS('Chrome')`, para não anunciar app nativo.

A sessão que já pareou com o pedido desligado não ganha o histórico completo num restart. É preciso um registro novo (Desconectar e ler o QR) com este código no ar.

## Como conferir

`npm test -- --testPathPattern=baileys.test.js --runInBand` — o socket sem `creds.me` nasce com `syncFullHistory: true` e o perfil Chrome.
