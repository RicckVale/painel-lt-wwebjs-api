# Fix: aguardar `creds.me.name` para presença `available` inicial e `offline_batch` no Baileys

## Problema
Logo após o pareamento por QR Code, o evento `connection === 'open'` dispara antes de `creds.me.name` estar preenchido. No Baileys, `sendPresenceUpdate('available')` ignora a chamada quando `me.name` está vazio (`no name present, ignoring presence update request...`). Sem a presença `available`, 5 segundos depois o fallback enviava `offline_batch`, fazendo o celular interpretar que a sessão fechou e interromper a sincronização (`Couldn't finish syncing`).

## O que mudou
- **`wwebjs/src/baileys/client.js`**:
  - No `open`, se `creds.me.name` ainda estiver vazio, a presença não é considerada enviada e o fallback de `offline_batch` não é agendado.
  - Adicionado disparo único por socket de `sendPresenceUpdate('available')` (`_ensureInitialPresenceAndOfflineBatch`) acionado assim que `creds.update` trouxer `me.name` ou pelo retry curto (`_startPresenceNameRetry`, a cada 2 s por até 30 s) se o nome já tiver sido gravado em `authState.creds.me.name`. Não inventa nome e não zera `lastInboundAt`. Falha gera apenas `warn`.
  - `_scheduleOfflineBatchFallback` passa a exigir `presenceSentForSock === true` antes de agendar e enviar `offline_batch` (mantendo o cancelamento quando `CB:ib,,offline_preview` chega antes).
- **`wwebjs/tests/baileys.test.js`**:
  - Adicionados testes garantindo que sem `me.name` no `open` não há envio de presença nem `offline_batch`, e que após `me.name` aparecer (via `creds.update` ou retry curto) a presença `available` sai uma vez antes do `offline_batch`.

## API e banco
Sem alterações de rotas, banco ou variáveis de ambiente.

## Validação
- `cd wwebjs && npx jest tests/baileys.test.js --maxWorkers=2`: 76/76 testes passando.
