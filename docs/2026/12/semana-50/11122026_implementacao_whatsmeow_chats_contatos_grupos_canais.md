# Implementação: whatsmeow — chats, contatos, grupos e canais (fatia 4) e integração com mensagens

Data: 11/12/2026. Repositório: `wwebjs`, módulo Go em `whatsmeow/`. O serviço Node continua sendo o de produção até o cutover.

## Problema

A fatia 4 do contrato (`docs/tecnicos/whatsmeow-contrato.md`) pede as rotas de conversas, contatos, grupos e canais, além do armazenamento local que o whatsmeow não tem: a lista de conversas e as mensagens recentes para o `getChats` e o `fetchMessages`.

A fatia de conversas, contatos e grupos e a fatia de mensagens foram feitas em paralelo. Quando as duas foram juntadas, o serviço ficou com três defeitos:

1. **O servidor não subia.** Cinco rotas eram registradas por dois módulos (`/chat/sendSeen`, `/client/sendSeen`, `/chat/sendStateTyping`, `/chat/sendStateRecording`, `/chat/clearState`), e o `net/http` entra em pânico com padrão duplicado.
2. **Webhooks em dobro.** Os dois módulos processavam o mesmo histórico, cada um com a sua tabela de mensagens. O CRM receberia `history_ready` duas vezes e o mesmo `message` de histórico duas vezes. O ingest trata `message` como mensagem ao vivo, então chatbot, notificação e lead scoring disparariam em dobro.
3. **`fetchMessages` incompleto.** O chatstore usava o serializador básico e não ficava sabendo do que a API enviava, editava ou apagava. Mensagem enviada pelo CRM não aparecia na conversa.

## O que mudou

- **Rotas de conversas, contatos e grupos**, feitas pelo terminal paralelo e juntadas aqui: `internal/handlers/chat`, `internal/handlers/contact` e `internal/handlers/groupchat`, sobre o store `internal/chatstore` (tabelas `floume_chats` e `floume_messages`, equivalentes a `src/baileys/store.js` + `historySync.js`). Os eventos de conversa (`unread_count`, `chat_archived`, `chat_muted`/`unmuted`, `chat_pinned`/`unpinned`) e de grupo (`group_join`, `group_leave`, `group_admin_changed`) saem do chatstore.
- **Cada rota pertence a um módulo só.** Digitando, gravando e clearState ficam no módulo de mensagens. O sendSeen fica no de conversas, porque além do recibo ele zera o contador de não lidas da lista.
- **Um publicador por webhook** (`internal/chatstore/link.go` e `internal/messaging/integration.go`):
  - `message`/`message_create` (inclusive do histórico, só id novo dentro de `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS`) e `media`: o motor de mensagens.
  - `history_ready`: o chatstore. Segue a regra do Node: imediato com `isLatest` depois do pareamento, com debounce nas reconexões, e nunca para pedido sob demanda.
  - O chatstore serializa as mensagens guardadas (fetchMessages, lastMessage, searchMessages) com o serializador completo do motor, em versão de leitura que não grava nada.
  - Envio, edição e exclusão feitos pela API chegam ao chatstore por um hook de mensagem própria. "Apagar só para mim" também tira a mensagem da conversa.
  - A ligação é feita por `chatstore.For`, uma vez por processo. O núcleo não foi alterado.
- **Canais (newsletter)**, módulo novo `internal/handlers/channel`. Entra o que o whatsmeow suporta: `/client/getChannels`, `getChannelByInviteCode`, `createChannel` (foto só em JPEG, conferida pelo conteúdo), `subscribeToChannel` e `unsubscribeFromChannel`; `/channel/getClassInfo`, `fetchMessages` (padrão 50, teto 100), `sendMessage` (só texto; mídia responde 501), `sendSeen`, `mute` e `unmute`. Pesquisa, editar nome, descrição, foto e reações, apagar, administradores, transferir e assinantes respondem `501 not_supported_by_baileys`. Canal não entra na lista de conversas e não gera webhook. O `api/` não usa canais hoje.
- **Etiquetas em `/client`** (`getLabels`, `getLabelById`, `getChatLabels`, `getChatsByLabelId`, `addOrRemoveLabels`) respondem 501, como no Node.

## API e banco

- Rotas: as listadas acima, todas com `x-api-key` e sessão conectada. Os textos de erro seguem o Node (`Chat not Found`, `Channel not Found`, `The chat is not a channel`, `The chat is not a group`). Erro interno vira código curto (`channel_info_failed`, `channel_send_failed` etc.) e o detalhe fica no log.
- Banco: tabelas próprias no SQLite do serviço (`<SESSIONS_PATH>/whatsmeow.db`), só com `CREATE TABLE IF NOT EXISTS`. As tabelas são `floume_chats` e `floume_messages` (chatstore) e `wm_messages` (motor de mensagens). Nenhuma mudança no MySQL do CRM.
- Variáveis: nenhuma nova. `BAILEYS_HISTORY_READY_DEBOUNCE_MS`, `BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS` e `BAILEYS_STORE_MAX_MESSAGES_PER_CHAT` passam a valer.

## Validação

Toolchain oficial go1.27.5 numa pasta temporária, porque o Server 2 continua sem Go. `CGO_ENABLED=0` e `-p=2`.

```
cd whatsmeow
go build ./... && go vet ./...
go test ./...
```

Resultado: todos os pacotes passam. Testes novos:

- `internal/messaging/integration_test.go`: o serializador de leitura não grava nem deduplica e lê o ack guardado. O hook avisa envio, edição e as duas exclusões, e envio que falhou não avisa. Sem `history_ready` duplicado.
- `internal/chatstore/chatstore_test.go`: histórico sem `message` quando o motor publica; edição e exclusão vindas da API aplicadas; `Link` liga tudo.
- `internal/handlers/channel/channel_test.go`: formato do canal, validação de id com os textos do Node, convite, criação com foto, seguir, silenciar, fetch com limite e teto, sendSeen, envio, 501 e falhas sem vazar erro interno.
- `internal/server/contract_test.go`: sobe o servidor com o registro de produção e chama as 149 rotas da tabela do contrato. Rota sem módulo falha o teste, a não ser que esteja na lista de pendentes, que só pode diminuir.

## Pendente

- **Rotas de cliente e sessão sem módulo** (lista `pendingRoutes` em `internal/server/contract_test.go`). Quatro são P0, usadas pelo `api/`: `GET /client/getClassInfo`, `GET /client/getState`, `GET /client/getWWebVersion` e `POST /client/setStatus`. As demais: presença, nome e foto do perfil, auto-download, `openChatWindow*`, `resetState`, `runMethod`, `setBackgroundSync` e `/localCallbackExample`. Sem as P0, o cutover não pode acontecer.
- **Duas cópias das mensagens** (`wm_messages` e `floume_messages`). Estão coerentes pela integração, mas cada mensagem é gravada duas vezes. O ideal é o chatstore ler do `msgstore`; a mudança é grande e ficou para depois, com testes dos dois lados.
- Pareamento real e teste com celular: nada desta fatia foi exercitado contra o WhatsApp de verdade.
- Instalar Go 1.26+ no Server 2.
