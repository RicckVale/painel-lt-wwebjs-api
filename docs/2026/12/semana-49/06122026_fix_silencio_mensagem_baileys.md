# Fix: sessão Baileys conectada parava de receber mensagem e o ping não via

**Data:** 06/12/2026  
**Tipo:** fix  
**Módulo:** sessões (`src/baileys/client.js`, `src/config.js`, `src/sessions.js`)

## Problema

A instância ficava `CONNECTED`, respondia o ping `w:p` e mesmo assim não entregava mensagem por dias. O dono só recuperava reiniciando o processo. O watchdog de novembro só derruba socket que falha o ping; ping ok zerava a suspeita e mascarava o buraco.

## O que mudou

- O ping `w:p` continua (intervalo, timeout e falhas seguidas iguais).
- Além dele, um relógio de mensagem. Começa no `connection open` (não no boot do processo). `messages.upsert` e `messages.update` zeram. `messaging-history.set` não zera. Ping bem-sucedido não zera.
- Se o silêncio passar de `BAILEYS_INBOUND_SILENCE_MS`, o watchdog chama o mesmo `_dropUnresponsiveSocket` com código 408. A reconexão é a de sempre. Não há logout e a pasta `baileys-<id>` permanece.
- A checagem roda no tick do ping. `BAILEYS_PROBE_INTERVAL_MS=0` desliga ping e relógio. `BAILEYS_INBOUND_SILENCE_MS=0` desliga só o relógio.
- O log de queda traz `sessionId`, `lastInboundEvent` (`connection.open`, `messages.upsert` ou `messages.update`) e `reason` (`silence` ou `ping`).
- Instância quieta de verdade reconecta a cada teto, sem desparear. Isso é aceito: mensagem perdida no intervalo não volta no histórico.

## API e banco

Nenhuma rota nem tabela nova.

| Variável | Padrão | Uso |
|---|---|---|
| `BAILEYS_INBOUND_SILENCE_MS` | 7200000 (2 h) | teto sem `messages.upsert`/`messages.update` em `CONNECTED`; 0 desliga |

## Validação

`npx jest tests/baileys.test.js --maxWorkers=2` no wwebjs: 59 testes passando. Cobertos: silêncio com ping ok encerra com 408 e reconecta sem `logout`; `messages.upsert` e `messages.update` adiam; duas falhas de ping seguem o 408 de ping.
