# Implementação: mensagens no serviço Go sobre whatsmeow

## Problema
O núcleo Go (sessões, QR, webhook) só publicava texto e metadados básicos. Para o `api/` trocar o motor Baileys pelo whatsmeow sem mudar, o serviço Go precisa receber, guardar, serializar e enviar mensagens no mesmo formato do wwebjs em Node (contrato em `docs/tecnicos/whatsmeow-contrato.md`, fatia 3).

## O que mudou
Só código novo em `whatsmeow/`. Do núcleo, apenas uma linha no registro de rotas (`internal/server/registry.go`). O código Node segue sendo o de produção.

- `internal/serialize`: serializador completo no formato do `serialize.js` (ids `fromMe_chat_id`, `from`/`to`/`author`, LID → `@c.us` quando o número é conhecido, tipo, corpo, `hasQuotedMsg` e `_data.quotedMsg`, mídia, menções, `location`, `vCards`, enquete, reação).
- `internal/media`: preparo de mídia para envio (imagem com miniatura, vídeo, GIF, áudio PTT com duração de OGG, documento, figurinha webp) e download de mídia por URL com teto de `MAX_ATTACHMENT_SIZE`.
- `internal/msgstore`: tabela `wm_messages` no mesmo `whatsmeow.db`, com o proto de cada mensagem. É o que permite saber se um id é novo, citar, encaminhar, editar, apagar, baixar mídia e, na fatia 4, responder o `fetchMessages` (`Service.List`).
- `internal/messaging`: motor de mensagens. Liga-se ao núcleo por `SetSerializer` e `OnEvent`, sem editar o núcleo.
- `internal/handlers/messages`: uma rota por arquivo, registradas com `messagehandlers.Routes`.

### Webhooks
| Origem no whatsmeow | Webhook |
|---|---|
| `events.Message` de terceiro, id novo | `message` (+ `media` se houver anexo e o callback estiver ligado) |
| `events.Message` própria (celular) e retorno do envio pela API | `message_create`, uma vez por id |
| retorno do `SendMessage` | `message_ack` com `ack: 1` |
| `events.Receipt` em conversa 1:1 | `message_ack` 2, 3 ou 4 (o armazenamento só sobe o ack) |
| `ReactionMessage` | `message_reaction` |
| `ProtocolMessage` de edição | `message_edit` |
| `ProtocolMessage` de revogação | `message_revoke_everyone` |
| `events.HistorySync` | `history_ready` (contagens, com debounce) e, para id novo dentro da janela, `message`/`message_create` |

### Envio
`POST /client/sendMessage` e `POST /message/reply` aceitam `contentType` `string`, `MessageMedia`, `MessageMediaFromURL`, `Location`, `Contact` e `Poll`, com as opções `caption`, `quotedMessageId`, `mentions`, `sendAudioAsVoice`, `sendVideoAsGif`, `sendMediaAsDocument`, `sendMediaAsSticker` e `media`. Demais rotas: `/message/{react, edit, delete, forward, downloadMedia, downloadMediaAsData, star, unstar, getQuotedMessage, getContact, getClassInfo, getGroupMentions}`, `/client/sendSeen`, `/chat/{sendSeen, sendStateTyping, sendStateRecording, clearState}`.

## Regra de histórico
Mantida a decisão gravada: mensagem de histórico só vira webhook se o id for novo no armazenamento **e** estiver dentro de `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS` (0 = nunca; negativo = sem limite). O ingest do CRM trata `message` como ao vivo (chatbot, notificação, lead scoring); o resto do histórico fica guardado e chega ao CRM pelo `fetchMessages`. Se a gravação do lote falhar, nada do lote vira webhook. `ON_DEMAND` não dispara `history_ready`.

## API e banco
- Rotas novas no serviço Go, com os caminhos e corpos do Node (lista acima). Rotas que já eram 501 no Node seguem 501 `not_supported_by_baileys`: `getInfo`, `getOrder`, `getPayment`, `getReactions`, `getPollVotes`. Também 501: `getMentions` (depende do armazenamento de contatos, fatia 4) e `runMethod` (sem allowlist, decisão do contrato).
- Mudança de contrato nos erros: falha inesperada responde código curto (`message_send_failed`, `media_upload_failed`, `media_download_failed`, `media_url_download_failed`, `operation_failed`) em vez da mensagem interna. "Mensagem não encontrada" segue 500 como no Node, porque 404 nessas rotas significa sessão inexistente para o `api/`.
- `POST /message/delete` sem `everyone` só tira a mensagem do armazenamento do serviço: o whatsmeow não tem o patch de "apagar para mim", então o celular continua mostrando.
- Banco: tabela nova `wm_messages` em `<SESSIONS_PATH>/whatsmeow.db`, criada no boot. Nada muda no MariaDB do CRM. Teto por conversa: `BAILEYS_STORE_MAX_MESSAGES_PER_CHAT` (padrão 500, mínimo 50). Mensagens de outra conta na mesma sessão são apagadas na conexão; `LoggedOut` apaga as mensagens da sessão.
- Variáveis de ambiente que passam a valer: `BAILEYS_HISTORY_READY_DEBOUNCE_MS`, `BAILEYS_STORE_MAX_MESSAGES_PER_CHAT`, `MAX_ATTACHMENT_SIZE` (também para mídia por URL e webhook `media`).

## Segurança
- Mídia por URL: só `http`/`https`, limite de tamanho, até 5 redirecionamentos, link-local (169.254.0.0/16, fe80::/10) bloqueado no IP já resolvido. Redes privadas ficam liberadas porque o CRM manda URLs internas; a rota exige `x-api-key`.
- vCard escapa quebras de linha no nome do contato.
- Sem segredo nem payload de cliente nos logs de erro (só sessionId e rota).

## Validação
Com o Go do workspace (`source /tmp/go-hnf6mwd722/env.sh`, go1.27.5), em `whatsmeow/`:

```bash
go build ./... && go vet ./...   # sem saída
gofmt -l internal cmd             # sem saída
go test -count=1 ./...            # todos ok
```

Testes com fakes e tabelas, sem WhatsApp real: `internal/serialize` (formatos, LID, grupo com `author`, quoted, mídia, enquete), `internal/media`, `internal/msgstore`, `internal/messaging` (eco único, ack 1..4 sem rebaixar, reação, edição, revogação, janela de histórico, `history_ready` com debounce, envio de cada tipo) e `internal/handlers/messages` (corpo, erros, registro das rotas).

## Pendências
- Validar com celular real: envio de mídia, PTT, enquete e edição só foram testados com fake do cliente.
- Recibo de grupo não vira `message_ack` (o núcleo descarta, como o Baileys de hoje, que emite `message-receipt.update` sem converter). Se o CRM precisar, tratar no núcleo.
- Fatia 4: rota `/chat/fetchMessages` sobre `messaging.Service.List`, `getMentions` com o armazenamento de contatos, `getPollVotes` com `poll_secrets`.
- `/client/syncHistory` e `/chat/syncHistory` (pedido sob demanda) ainda não implementados.
