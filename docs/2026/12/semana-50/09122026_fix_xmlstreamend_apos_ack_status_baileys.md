# Fix: ignorar `CB:xmlstreamend` imediato após `stream:error` de ack de status no Baileys

## Problema
A cada ~50 minutos o servidor do WhatsApp envia `CB:stream:error` com filho único `<ack class="status"/>` (hoje `type="text"`) e, cerca de 100 ms depois, envia `CB:xmlstreamend`. O `_guardStatusAckStreamError` já ignorava o `CB:stream:error`, mas o handler original do Baileys para `CB:xmlstreamend` continuava chamando `end()` com código `428` (`Connection Terminated by Server`), derrubando e reconectando a sessão em ciclo e disparando no celular a notificação `Syncing with WhatsApp on Google Chrome (macOS) stopped`.

## O que mudou
- **`wwebjs/src/baileys/client.js` (`_guardStatusAckStreamError`)**:
  - Ao ignorar um `CB:stream:error` de ack inofensivo (sem `attrs.code`, filho único `ack` com `class="status"` ou `type="media"`), abre uma janela curta de **1 s** (`ignoreXmlStreamEndUntil = Date.now() + 1000`).
  - Intercepta `CB:xmlstreamend`: se chegar dentro dessa janela de 1 s e o websocket ainda estiver aberto (`ws.isOpen !== false`), consome a janela, registra `warn` e não chama os handlers originais de `CB:xmlstreamend`, mantendo a sessão `CONNECTED`.
  - Se o websocket já estiver fechado (`ws.isOpen === false`), se o `xmlstreamend` chegar fora da janela de 1 s ou sem ack anterior, ou se vier outro `stream:error`, encaminha normalmente para os handlers originais do Baileys (`end()` e reconexão).
- **`wwebjs/tests/baileys.test.js`**:
  - Adicionado suporte a `CB:xmlstreamend` no mock de `ws` e 3 novos testes cobrindo: `ack class=status` + `CB:xmlstreamend` com `ws` aberto (não chama `end()`), com `ws` fechado (chama `end()`) e `CB:xmlstreamend` sem ack anterior (chama `end()`).

## API e banco
Sem alterações de rotas, banco ou variáveis de ambiente.

## Validação
- `cd wwebjs && npx jest tests/baileys.test.js --maxWorkers=2`: 79/79 testes passando.
