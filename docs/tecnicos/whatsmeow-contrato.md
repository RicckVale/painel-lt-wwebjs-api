# Contrato wwebjs ↔ whatsmeow (migração do Baileys)

Status: **implementado**. Desde o cutover de 11/12/2026 o serviço Go é o único motor do repositório: ver `whatsmeow.md` e `deploy-producao.md`. As referências a `src/*`, `tests/*` e `sessions.js` neste documento apontam para o código Node removido; ele continua na tag de rollback e no histórico do git. O teste `scripts/contract-p0.mjs` confere as rotas P0 desta tabela contra o binário.

Decisão do dono: troca total do Baileys pelo [whatsmeow](https://github.com/tulir/whatsmeow) (Go), removendo o Baileys ao final. O serviço Go em `wwebjs/whatsmeow/` expõe **a mesma API HTTP** (rotas de `src/routes.js`), os **mesmos webhooks** (`POST` com `{ dataType, data, sessionId }`) e o **mesmo WebSocket** do wwebjs atual, para o `api/` (módulo WWEBJS, só fala HTTP REST) e o `web/` quase não mudarem.

## 0. Fontes e estado do ambiente

- Lido no wwebjs atual: `src/routes.js`, `src/controllers/*`, `src/baileys/{client,serialize,store,structures,jid}.js`, `src/sessions.js`, `src/websocket.js`, `src/middleware.js`, `src/utils.js`, `src/config.js`, `swagger.json`, `tests/*` (`tests/baileys.test.js` tem 1557 linhas de cenários que viram o critério de aceite).
- Lido no `api/`: `src/wwebjs/wwebjs-adapter.service.ts` (cliente HTTP), `wwebjs-ingest.service.ts` (consumo dos webhooks), `wwebjs-webhook.controller.ts` (`POST /webhook/whatsapp`), e os callers em `wwebjs-sync`, `wwebjs-advanced`, `crm-wwebjs-driver`, `crm-unified`, `v1-inbox`, `chatbot`, `mcp/tools/flows`.
- Documentação do whatsmeow: pesquisada via pkg.go.dev e README (ver seção 3 e as marcações "confirmar").
- **Go não está instalado no servidor**: `go version` → `command not found`; `/usr/local/go/bin` e `~/go` inexistentes. A fatia 2 compilou e testou com um toolchain oficial (go1.27.5) baixado numa pasta temporária do terminal; a instalação no servidor continua pendente.
- **Versão exigida pelo whatsmeow**: `go 1.26.0` com `toolchain go1.27.4` (lido no `go.mod` do branch `main`, em 11/12/2026). Pré-requisito da fatia 2: instalar Go 1.26+ no servidor de build e rodar `go version` antes de qualquer código Go.

## 1. Rotas HTTP

### 1.1 Convenções observadas (o contrato que o `api/` depende)

| Item | Comportamento atual (Baileys) | Fonte |
|---|---|---|
| Autenticação | header `x-api-key` igual a `API_KEY`; senão `403 {success:false,error:"Invalid API key"}`. Sem `API_KEY` configurada, não exige chave. | `middleware.js` `apikey` |
| `sessionId` | regex `^[\w-]+$`; senão `422 {success:false,error:"Session should be alphanumerical or -"}` | `middleware.js` `sessionNameValidation` |
| Sessão não existe / não conectada | `sessionValidation` → `404 {success:false,error:"session_not_found"}` ou `"session_not_connected"` | `middleware.js` `sessionValidation`, `sessions.js` `validateSession` |
| Sucesso | `{success:true, ...campo}`; a maioria usa `result`; várias rotas têm campo próprio (`chats`, `contacts`, `messages`, `chat`, `contact`, `group`, `inviteCode`, `channels`, `messageMedia`…) | `controllers/*.js` |
| Erro genérico | `{success:false, error:"<texto>"}` (`sendErrorResponse`) | `utils.js` |
| Não suportado | `501 {success:false, error:"not_supported_by_baileys", message:"not_supported_by_baileys"}` | `utils.js` `sendErrorResponse`, `structures.js` |
| Start | `202 {success:true,message:"session_initialization_started"}` ou `"session_initialization_in_progress"`; sessão já conectada `200 {success:true,message:"session_already_connected"}` | `sessionController.js` |
| Status | `{success, state, message}`: conectado `state:"CONNECTED"`; `{success:false,state:null,message:"session_not_found"}`; `{success:false,state,message:"session_not_connected"}` | `sessions.js` `validateSession` |
| Stop / restart / terminate | `{success:true,message:"Session stopped successfully" \| "Restarted successfully" \| "Logged out successfully"}`; terminate sem sessão: `"session_not_found_auth_removed"` | `sessionController.js` |
| QR | `GET /session/qr/:id` → `{success:true, qr}` ou `{success:false,message:"qr code not ready or already scanned"}`; imagem em `/qr/:id/image` (binário) | `sessionController.js` |
| Pareamento | `POST /session/requestPairingCode/:id` body `{phoneNumber}` → `{success:true, result, pairingCode}`; sem telefone `400` | `sessionController.js`, `tests/baileys.test.js` |

### 1.2 Campos que o `api/` lê das respostas

| Rota (api chama) | Campos lidos pelo `api/` | Observação |
|---|---|---|
| `GET /session/start/:id` | `success`, `message`, `status` 202 | `initializationPending` vem de 202 ou de `message` com `session_initialization` |
| `GET /session/status/:id` | `state`, `message`, `success` | normaliza `STARTING`, `WAITING_QR`, `CONNECTED`, `NOT_FOUND` |
| `GET /session/qr/:id` | `qr` | |
| `GET /session/getSessions` | `result` (array de ids) | |
| `GET /client/getClassInfo/:id` | `sessionInfo.pushname`, `sessionInfo.wid.user` ou `sessionInfo.me.user`, `sessionInfo.platform` | |
| `GET /client/getChats/:id` | `chats[]` (serializeChat: `id`, `name`, `isGroup`, `unreadCount`, `timestamp`, `archived`, `pinned`, `isMuted`, `muteExpiration`, `lastMessage`) | timeout pesado |
| `GET /client/getContacts/:id` | `contacts[]` (serializeContact: `id`, `number`, `name`, `pushname`, `isGroup`, `isUser`, `isMyContact`, `isBlocked`, `lid`) | |
| `POST /chat/fetchMessages/:id` | `messages[]` (serializeMessage) | timeout pesado; depende do histórico |
| `POST /client/sendMessage/:id` | `message` (serializeMessage; o `api/` lê `message.id._serialized`, `message.id.id`, `message.key.id`) | `contentType` usado pelo `api/`: `string`, `MessageMedia`, `MessageMediaFromURL` |
| `POST /client/createGroup/:id` | `response` (objeto do grupo; `api/` devolve como `group`) | |
| `POST /groupChat/getInviteCode/:id` | `inviteCode` | |
| `POST /client/getChannels/:id` | `channels` ou `result` | api não usa canais hoje |
| `POST /client/getNumberId`, `isRegisteredUser` | `result` | |
| `POST /message/downloadMediaAsData/:id` | corpo binário ou `messageMedia` (`mimetype`, `data` base64, `filename`) | `downloadMessageMediaBuffer` (sync/ingest) |
| `POST /client/getContactLidAndPhone/:id` | `result` (`user`, `server`, `_serialized`) | usado no ingest para LID→telefone |
| `POST /groupChat/getGroupMembershipRequests/:id` | `result` | |
| `POST /client/getProfilePicUrl/:id` | `result` (URL) | |

### 1.3 Tabela completa de rotas

Gerada a partir do `swagger.json` (149 entradas: 147 em `routes.js` + `/ping` + `/localCallbackExample`). **Prioridade**: P0 = chamada pelo `api/` (método do adapter com caller fora de `wwebjs-adapter.service.ts`, ou usada internamente por um P0; ex.: `startSession` faz retry com `terminateInactiveSessions`); P1 = existe no wwebjs e não é chamada pelo `api/`; P2 = canais/newsletter (o `api/` não usa). **501 hoje** = já responde `not_supported_by_baileys`. A fatia de paridade deve cobrir **todos os P0** sem 501 e manter os 501 de P0 como 501 até o item da seção 4 ser implementado.

Contagem: 61 P0 · 71 P1 · 17 P2. Os P0 que hoje já são 501 (labels, `getCommonGroups`) continuam sendo o principal ganho de implementação; o `api/` já trata esse 501 hoje.

| Prioridade | Método | Path | Entrada (JSON; `*` = obrigatório) | Resumo (swagger) | 501 hoje |
|---|---|---|---|---|---|
| P1 | POST | `/localCallbackExample` | — | Local callback | — |
| P1 | GET | `/ping` | — | Health check | — |
| P0 | GET | `/session/getSessions` | — | Get all sessions | — |
| P0 | GET | `/session/qr/{sessionId}` | — | Get session QR code | — |
| P0 | POST | `/session/requestPairingCode/{sessionId}` | phoneNumber, showNotification | Request authentication via pairing code | — |
| P0 | GET | `/session/start/{sessionId}` | — | Start new session | — |
| P0 | GET | `/session/status/{sessionId}` | — | Get session status | — |
| P0 | GET | `/session/stop/{sessionId}` | — | Stop session | — |
| P0 | GET | `/session/terminate/{sessionId}` | — | Terminate session | — |
| P0 | GET | `/session/terminateInactive` | — | Terminate inactive sessions | — |
| P1 | GET | `/session/getPageScreenshot/{sessionId}` | — | Get page screenshot | sim |
| P1 | GET | `/session/qr/{sessionId}/image` | — | Get session QR code as image | — |
| P1 | GET | `/session/restart/{sessionId}` | — | Restart session | — |
| P1 | GET | `/session/terminateAll` | — | Terminate all sessions | — |
| P0 | POST | `/client/acceptInvite/{sessionId}` | inviteCode | Accept an invitation to join a group | — |
| P0 | POST | `/client/addOrRemoveLabels/{sessionId}` | labelIds, chatIds | Change labels in chats | sim |
| P0 | POST | `/client/archiveChat/{sessionId}` | chatId | Archive the chat | — |
| P0 | POST | `/client/createGroup/{sessionId}` | title, participants, options | Create a new group | — |
| P0 | POST | `/client/getChatById/{sessionId}` | chatId | Get the chat | — |
| P0 | GET | `/client/getChats/{sessionId}` | — | Get all current chats | — |
| P0 | GET | `/client/getClassInfo/{sessionId}` | — | Get current connection information | — |
| P0 | POST | `/client/getCommonGroups/{sessionId}` | contactId | Get the contact's common groups | sim |
| P0 | POST | `/client/getContactById/{sessionId}` | contactId | Get the contact | — |
| P0 | POST | `/client/getContactLidAndPhone/{sessionId}` | userIds | Get contact lid and phone | — |
| P0 | GET | `/client/getContacts/{sessionId}` | — | Get all current contacts | — |
| P0 | POST | `/client/getLabels/{sessionId}` | — | Get all current labels | sim |
| P0 | POST | `/client/getProfilePicUrl/{sessionId}` | contactId | Return the contact ID's profile picture URL | — |
| P0 | GET | `/client/getState/{sessionId}` | — | Get the current connection state for the client | — |
| P0 | GET | `/client/getWWebVersion/{sessionId}` | — | Return the version of WhatsApp Web currently being run | — |
| P0 | POST | `/client/markChatUnread/{sessionId}` | chatId | Mark the chat as unread | — |
| P0 | POST | `/client/muteChat/{sessionId}` | chatId, unmuteDate | Mute the chat | — |
| P0 | POST | `/client/pinChat/{sessionId}` | chatId | Pin the chat | — |
| P0 | POST | `/client/searchMessages/{sessionId}` | query, options | Search for messages | — |
| P0 | POST | `/client/sendMessage/{sessionId}` | chatId, contentType, content, options | Send a message to a specific chatId | — |
| P0 | POST | `/client/setStatus/{sessionId}` | status | Set the current user's status message | — |
| P0 | POST | `/client/unarchiveChat/{sessionId}` | chatId | Changes archive state of the chat | — |
| P0 | POST | `/client/unmuteChat/{sessionId}` | chatId | Unmute the chat | — |
| P0 | POST | `/client/unpinChat/{sessionId}` | chatId | Unpin the chat | — |
| P1 | POST | `/client/createChannel/{sessionId}` | title, options | Create a new channel | sim |
| P1 | DELETE | `/client/deleteProfilePicture/{sessionId}` | — | Delete the current user's profile picture | — |
| P1 | POST | `/client/getBlockedContacts/{sessionId}` | — | Get all blocked contacts by host account | — |
| P1 | POST | `/client/getChannelByInviteCode/{sessionId}` | inviteCode | Get channel by invite code | sim |
| P1 | GET | `/client/getChannels/{sessionId}` | — | Get channels from the client | sim |
| P1 | POST | `/client/getChatLabels/{sessionId}` | chatId | Get all labels assigned to the chat | sim |
| P1 | POST | `/client/getChats/{sessionId}` | searchOptions | Get all current chats with optional search parameters | — |
| P1 | POST | `/client/getChatsByLabelId/{sessionId}` | labelId | Get all chats for a specific label | sim |
| P1 | POST | `/client/getContactDeviceCount/{sessionId}` | userId | Get user device count | sim |
| P1 | POST | `/client/getCountryCode/{sessionId}` | number | Get the country code | sim |
| P1 | POST | `/client/getFormattedNumber/{sessionId}` | number | Get the formatted number | sim |
| P1 | POST | `/client/getInviteInfo/{sessionId}` | displayName | Return invite information | — |
| P1 | POST | `/client/getLabelById/{sessionId}` | labelId | Get the label | sim |
| P1 | POST | `/client/getNumberId/{sessionId}` | number | Get the registered WhatsApp ID for a number | — |
| P1 | POST | `/client/isRegisteredUser/{sessionId}` | number | Check if a given ID is registered in WhatsApp | — |
| P1 | POST | `/client/openChatWindow/{sessionId}` | chatId | Open the chat window | — |
| P1 | POST | `/client/openChatWindowAt/{sessionId}` | messageId | Open the chat window to the position of the message | — |
| P1 | POST | `/client/resetState/{sessionId}` | — | Force reset of connection state for the client | sim |
| P1 | POST | `/client/runMethod/{sessionId}` | method, options | Execute a method on the client | — |
| P1 | POST | `/client/searchChannels/{sessionId}` | searchOptions | Search channels | sim |
| P1 | POST | `/client/sendPresenceAvailable/{sessionId}` | — | Mark the client as online | — |
| P1 | POST | `/client/sendPresenceUnavailable/{sessionId}` | — | Mark the client as unavailable | — |
| P1 | POST | `/client/sendSeen/{sessionId}` | chatId | Mark the chat as seen | — |
| P1 | POST | `/client/setAutoDownloadAudio/{sessionId}` | flag | Set auto load download audio flag | sim |
| P1 | POST | `/client/setAutoDownloadDocuments/{sessionId}` | flag | Set auto load download documents flag | sim |
| P1 | POST | `/client/setAutoDownloadPhotos/{sessionId}` | flag | Set auto load download photos flag | sim |
| P1 | POST | `/client/setAutoDownloadVideos/{sessionId}` | flag | Set auto load download videos flag | sim |
| P1 | POST | `/client/setBackgroundSync/{sessionId}` | flag | Change the background synchronization setting | — |
| P1 | POST | `/client/setDisplayName/{sessionId}` | pictureMimetype, pictureData | Set the current user | — |
| P1 | POST | `/client/setProfilePicture/{sessionId}` | pictureMimetype, pictureData | Set the current user\'s profile picture | — |
| P1 | POST | `/client/subscribeToChannel/{sessionId}` | channelId | Subscribe to a channel | sim |
| P1 | POST | `/client/syncHistory/{sessionId}` | chatId | Sync chat history | — |
| P1 | POST | `/client/unsubscribeFromChannel/{sessionId}` | channelId, options | Unsubscribe from channel | sim |
| P0 | POST | `/chat/fetchMessages/{sessionId}` | chatId, searchOptions | Load chat messages | — |
| P0 | POST | `/chat/markUnread/{sessionId}` | chatId | Mark this chat as unread | — |
| P0 | POST | `/chat/sendSeen/{sessionId}` | chatId | Set the message as seen | — |
| P0 | POST | `/chat/sendStateTyping/{sessionId}` | chatId | Simulate typing in chat | — |
| P0 | POST | `/chat/syncHistory/{sessionId}` | chatId | Sync chat history | — |
| P1 | POST | `/chat/changeLabels/{sessionId}` | chatId, labelIds | Add or remove labels | sim |
| P1 | POST | `/chat/clearMessages/{sessionId}` | chatId | Clear all messages from the chat | — |
| P1 | POST | `/chat/clearState/{sessionId}` | chatId | Stop typing or recording in chat immediately | — |
| P1 | POST | `/chat/delete/{sessionId}` | chatId | Delete the chat | — |
| P1 | POST | `/chat/getClassInfo/{sessionId}` | chatId | Get the chat | — |
| P1 | POST | `/chat/getContact/{sessionId}` | chatId | Get the contact | — |
| P1 | POST | `/chat/getLabels/{sessionId}` | chatId | Return all labels | sim |
| P1 | POST | `/chat/runMethod/{sessionId}` | chatId, method, options | Execute a method on the chat | — |
| P1 | POST | `/chat/sendStateRecording/{sessionId}` | chatId | Simulate recording audio | — |
| P0 | POST | `/groupChat/addParticipants/{sessionId}` | chatId, participantIds, options | Add the participants | — |
| P0 | POST | `/groupChat/approveGroupMembershipRequests/{sessionId}` | chatId, options | Approve membership request | — |
| P0 | POST | `/groupChat/deletePicture/{sessionId}` | chatId | Delete the group picture | — |
| P0 | POST | `/groupChat/demoteParticipants/{sessionId}` | chatId, participantIds | Demote the participants | — |
| P0 | POST | `/groupChat/getClassInfo/{sessionId}` | chatId | Get the group | — |
| P0 | POST | `/groupChat/getGroupMembershipRequests/{sessionId}` | chatId | Get the membership requests | — |
| P0 | POST | `/groupChat/getInviteCode/{sessionId}` | chatId | Get the invite code | — |
| P0 | POST | `/groupChat/leave/{sessionId}` | chatId | Leave the group | — |
| P0 | POST | `/groupChat/promoteParticipants/{sessionId}` | chatId, participantIds | Promote the participants | — |
| P0 | POST | `/groupChat/rejectGroupMembershipRequests/{sessionId}` | chatId, options | Reject membership request | — |
| P0 | POST | `/groupChat/removeParticipants/{sessionId}` | chatId, participantIds | Remove the participants | — |
| P0 | POST | `/groupChat/revokeInvite/{sessionId}` | chatId | Invalidate the invite code | — |
| P0 | POST | `/groupChat/setDescription/{sessionId}` | chatId, description | Update the group description | — |
| P0 | POST | `/groupChat/setInfoAdminsOnly/{sessionId}` | chatId, adminsOnly | Update the info group settings | — |
| P0 | POST | `/groupChat/setMessagesAdminsOnly/{sessionId}` | chatId, adminsOnly | Update the message group settings | — |
| P0 | POST | `/groupChat/setPicture/{sessionId}` | chatId, pictureMimeType, pictureData | Set the group picture | — |
| P0 | POST | `/groupChat/setSubject/{sessionId}` | chatId, subject | Update the group subject | — |
| P1 | POST | `/groupChat/runMethod/{sessionId}` | chatId, method, options | Execute a method on the group | — |
| P0 | POST | `/message/delete/{sessionId}` | chatId, messageId, everyone, clearMedia | Delete a message from the chat | — |
| P0 | POST | `/message/downloadMedia/{sessionId}` | chatId, messageId | Download attached message media | — |
| P0 | POST | `/message/downloadMediaAsData/{sessionId}` | chatId, messageId | Download attached message media as binary data | — |
| P0 | POST | `/message/forward/{sessionId}` | chatId, messageId, destinationChatId | Delete a message from the chat | — |
| P0 | POST | `/message/getContact/{sessionId}` | chatId, messageId | Get the contact | — |
| P0 | POST | `/message/react/{sessionId}` | chatId, messageId, reaction | React with an emoji | — |
| P0 | POST | `/message/reply/{sessionId}` | chatId, messageId, contentType, content, options | Send a message as a reply | — |
| P1 | POST | `/message/edit/{sessionId}` | chatId, messageId, content, options | Edit the message | — |
| P1 | POST | `/message/getClassInfo/{sessionId}` | chatId, messageId | Get message | — |
| P1 | POST | `/message/getGroupMentions/{sessionId}` | chatId, messageId | Get groups mentioned in this message | — |
| P1 | POST | `/message/getInfo/{sessionId}` | chatId, messageId | Get information about message delivery status | sim |
| P1 | POST | `/message/getMentions/{sessionId}` | chatId, messageId | Get the contacts mentioned | — |
| P1 | POST | `/message/getOrder/{sessionId}` | chatId, messageId | Get the order details | sim |
| P1 | POST | `/message/getPayment/{sessionId}` | chatId, messageId | Get the payment details | sim |
| P1 | POST | `/message/getPollVotes/{sessionId}` | chatId, messageId | Get poll vote results for a message with a poll | sim |
| P1 | POST | `/message/getQuotedMessage/{sessionId}` | chatId, messageId | Get the quoted message | — |
| P1 | POST | `/message/getReactions/{sessionId}` | chatId, messageId | Get the reactions associated | sim |
| P1 | POST | `/message/runMethod/{sessionId}` | chatId, messageId, method, options | Execute a method on the message | — |
| P1 | POST | `/message/star/{sessionId}` | chatId, messageId | Star the message | — |
| P1 | POST | `/message/unstar/{sessionId}` | chatId, messageId | Unstar the message | — |
| P1 | POST | `/contact/block/{sessionId}` | contactId | Block contact | — |
| P1 | POST | `/contact/getAbout/{sessionId}` | contactId | Get the contact's current info | — |
| P1 | POST | `/contact/getChat/{sessionId}` | contactId | Get the chat | — |
| P1 | POST | `/contact/getClassInfo/{sessionId}` | contactId | Get the contact | — |
| P1 | POST | `/contact/getCommonGroups/{sessionId}` | contactId | Get the contact's common groups | sim |
| P1 | POST | `/contact/getCountryCode/{sessionId}` | contactId | Get the country code | sim |
| P1 | POST | `/contact/getFormattedNumber/{sessionId}` | contactId | Get the formatted phone number | — |
| P1 | POST | `/contact/getProfilePicUrl/{sessionId}` | contactId | Get the profile picture URL | — |
| P1 | POST | `/contact/unblock/{sessionId}` | contactId | Unblock the contact | — |
| P2 | POST | `/channel/acceptChannelAdminInvite/{sessionId}` | chatId | Accept channel admin invite | — |
| P2 | POST | `/channel/deleteChannel/{sessionId}` | chatId | Delete a channel you created | — |
| P2 | POST | `/channel/demoteChannelAdmin/{sessionId}` | chatId, userId | Demotes a channel admin to a regular subscriber | — |
| P2 | POST | `/channel/fetchMessages/{sessionId}` | chatId, searchOptions | Load channel messages | — |
| P2 | POST | `/channel/getClassInfo/{sessionId}` | chatId | Get the channel | — |
| P2 | POST | `/channel/getSubscribers/{sessionId}` | chatId, limit | Gets the subscribers of the channel (only those who are in your contact list) | — |
| P2 | POST | `/channel/mute/{sessionId}` | chatId | Mute the channel | — |
| P2 | POST | `/channel/revokeChannelAdminInvite/{sessionId}` | chatId, userId | Revokes a channel admin invitation sent to a user by a channel owner | — |
| P2 | POST | `/channel/sendChannelAdminInvite/{sessionId}` | chatId, userId, options | Sends a channel admin invitation to a user | — |
| P2 | POST | `/channel/sendMessage/{sessionId}` | chatId, contentType, content, options | Sends a message to this channel | — |
| P2 | POST | `/channel/sendSeen/{sessionId}` | chatId | Send seen status to the channel | — |
| P2 | POST | `/channel/setDescription/{sessionId}` | chatId, newDescription | Update a channel description | — |
| P2 | POST | `/channel/setProfilePicture/{sessionId}` | chatId, newProfilePictureUrl, newProfilePictureMedia | Update a channel profile picture | — |
| P2 | POST | `/channel/setReactionSetting/{sessionId}` | chatId, reactionCode | Updates available reactions to use in the channel | — |
| P2 | POST | `/channel/setSubject/{sessionId}` | chatId, newSubject | Set the subject of the channel | — |
| P2 | POST | `/channel/transferChannelOwnership/{sessionId}` | chatId, newOwnerId, options | Transfers a channel ownership to another user | — |
| P2 | POST | `/channel/unmute/{sessionId}` | chatId | Unmute the channel | — |

Rotas P0 que o `api/` chama com `contentType` específico em `POST /client/sendMessage/:id`: `string` (texto), `MessageMedia` (`{mimetype,data,filename}` + `options`: `sendVideoAsGif`, `sendAudioAsVoice`, `caption`), `MessageMediaFromURL` (`content` = URL). `Location`, `Contact`, `Poll`, `Buttons`, `List` existem no wwebjs mas o `api/` não usa (P1).

## 2. Webhook e WebSocket

### 2.1 Envelope e entrega

- Saída: `POST {BASE_WEBHOOK_URL}` (ou `{SESSIONID_EM_MAIUSCULO}_WEBHOOK_URL`, se existir) com body `{"dataType":"<evento>","data":<payload>,"sessionId":"<id>"}` e header `x-api-key: API_KEY`. Fire-and-forget: sem retry, só log (`utils.js` `triggerWebhook`). `ENABLE_WEBHOOK` liga/desliga; `DISABLED_CALLBACKS` (separado por `|`) pula eventos.
- Entrada no `api/`: `POST /webhook/whatsapp` (`wwebjs-webhook.controller.ts`), `@Public()`. Autentica `x-webhook-secret` ou `x-api-key` contra `WWEBJS_WEBHOOK_SECRET`; sem o secret configurado, aceita tudo (o próprio controller loga aviso). **O Go precisa enviar o mesmo `x-api-key`** (mantém a regra atual).
- `data` ausente em `ready` e `authenticated` (o JSON sai sem a chave `data`).

### 2.2 Eventos (nome, origem no wwebjs atual, payload, consumo no `api/`)

| dataType | Disparado em (`src/sessions.js` / `src/baileys/client.js`) | `data` | `api/` ingest |
|---|---|---|---|
| `qr` | `client.emit('qr')` | `{qr}` (string) | `handleQrEvent` |
| `authenticated` | `emit('authenticated')` | — | `reconcileConnectedState(true)` |
| `ready` | `emit('ready')` | — | `handleReadyEvent` |
| `disconnected` | `emit('disconnected', reason)` | `{reason}`; reasons: `LOGOUT`, `CONFLICT`, `FORBIDDEN`, `MULTIDEVICE_MISMATCH`, `CONNECTION_LOST` | `handleDisconnectedEvent` |
| `auth_failure` | `emit('auth_failure', mensagemDeErro)` em `client.js` (fechamento de conexão) | `{msg}` com `msg` string | `handleDisconnectedEvent` |
| `code` | `emit('code', code)` no pareamento | `{code}` | só log (transitório) |
| `message` | `emit('message', msg)` (ao vivo e histórico com idade ≤ `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS`, id novo) | `{message}` (Message serializada) | `handleIncomingMessage` |
| `message_create` | `emit('message_create', msg)` (eco da própria API ou do celular; uma vez por id) | `{message}` | `handleOutgoingMessage` |
| `message_ack` | `emit('message_ack', msg, status-1)` | `{message, ack}`; `ack`: -1 erro, 0 pendente, 1 servidor, 2 entregue, 3 lido, 4 reproduzido | `handleAck` |
| `message_reaction` | `emit('message_reaction', {...})` | `{reaction:{id,orphan,reaction,timestamp,read,msgId,senderId,fromMe,ack}}` | `handleMessageReaction` |
| `message_edit` | `emit('message_edit', msg, newBody, prevBody)` | `{message,newBody,prevBody}` | `handleMessageEditEvent` |
| `message_revoke_everyone` | `emit('message_revoke_everyone', msg, revokedMsg)` | `{message,revokedMsg}` | `handleMessageRevokeEveryone` |
| `history_ready` | `emit('history_ready', {syncType,isLatest,chats,messages})` (`client.js` `_flushHistoryBatch`) | `chats` e `messages` são **contagens** (números), nunca arrays | `handleHistoryReady` |
| `chat_archived` | `emit('chat_archived', {...base, archived, currState, prevState})` | payload do chat | `handleChatArchived` |
| `unread_count` | `emit('unread_count', {...base, unreadCount})` | payload do chat | `handleUnreadCount` |
| `media` | `sessions.js`, após `message` com `hasMedia` e `size < MAX_ATTACHMENT_SIZE` | `{messageMedia:{mimetype,data(base64),filename}, message}` | `handleMediaEvent` (background) |
| `loading_screen`, `change_state` | forward/transitório | — | só log |
| `group_join`, `group_leave`, `group_admin_changed` | `_onGroupParticipants` | `{notification:{id,chatId,author,type,recipientIds,timestamp}}` | **não tratado**: cai em `default` e gera `warn "Evento não tratado"` |
| `call` | `emit('call')` (forward) | `{call}` | não tratado (`warn`) |
| `history_sync` | `emit('history_sync', {...contagens})` | — | **não é encaminhado** (não está na lista de `forward`) |

Eventos que o ingest trata e **nenhum emissor atual produz**: `chat_unarchived`, `chat_muted`, `chat_unmuted`, `chat_pinned`, `chat_unpinned`. Hoje, mutar/fixar/arquivar pelo celular **não chega ao CRM por webhook** (só `chat_archived` e `unread_count` chegam). No whatsmeow, esses eventos vêm do app-state (seção 4): decidir se os emitimos de fato.

### 2.3 Exemplos de JSON (formato real, derivado de `serialize.js`)

`message` (texto recebido 1:1):

```json
{
  "dataType": "message",
  "sessionId": "minha-sessao",
  "data": {
    "message": {
      "_data": {
        "id": { "fromMe": false, "remote": "5511999990000@c.us", "id": "3EB0A1B2C3D4", "_serialized": "false_5511999990000@c.us_3EB0A1B2C3D4" },
        "body": "Olá", "type": "chat", "t": 1765450000, "from": "5511999990000@c.us", "to": "5511888880000@c.us",
        "notifyName": "Maria", "ack": 0, "isNewMsg": true, "star": false, "broadcast": false, "fromMe": false
      },
      "id": { "fromMe": false, "remote": "5511999990000@c.us", "id": "3EB0A1B2C3D4", "_serialized": "false_5511999990000@c.us_3EB0A1B2C3D4" },
      "ack": 0, "hasMedia": false, "body": "Olá", "type": "chat", "timestamp": 1765450000,
      "from": "5511999990000@c.us", "to": "5511888880000@c.us", "fromMe": false,
      "hasQuotedMsg": false, "isForwarded": false, "isStatus": false, "mentionedIds": [], "vCards": [], "links": []
    }
  }
}
```

`message` de grupo: acrescenta `author` = JID `@c.us` do participante em `_data.author`/`author`, e `id.participant`; `from` = `@g.us`.

`message_ack` (lido):

```json
{ "dataType": "message_ack", "sessionId": "minha-sessao",
  "data": { "message": { "id": { "fromMe": true, "remote": "5511999990000@c.us", "id": "3EB0A1B2C3D4", "_serialized": "true_5511999990000@c.us_3EB0A1B2C3D4" }, "ack": 3, "fromMe": true }, "ack": 3 } }
```

`message_reaction`:

```json
{ "dataType": "message_reaction", "sessionId": "minha-sessao",
  "data": { "reaction": { "id": { "fromMe": false, "remote": "5511999990000@c.us", "id": "3EB0REACT", "_serialized": "false_5511999990000@c.us_3EB0REACT" },
    "orphan": 0, "reaction": "👍", "timestamp": 1765450100, "read": false,
    "msgId": { "fromMe": true, "remote": "5511999990000@c.us", "id": "3EB0A1B2C3D4", "_serialized": "true_5511999990000@c.us_3EB0A1B2C3D4" },
    "senderId": "5511999990000@c.us", "fromMe": false, "ack": 1 } } }
```

`qr`: `{"dataType":"qr","sessionId":"minha-sessao","data":{"qr":"2@AbC...,..."}}`

`disconnected`: `{"dataType":"disconnected","sessionId":"minha-sessao","data":{"reason":"LOGOUT"}}`

`history_ready`: `{"dataType":"history_ready","sessionId":"minha-sessao","data":{"syncType":"RECENT","isLatest":true,"chats":12,"messages":340}}`. `chats` e `messages` são contagens (confirmado em `client.js` `_flushHistoryBatch`). O `api/` só usa o disparo; o contrato novo mantém contagens.

`unread_count`: `{"dataType":"unread_count","sessionId":"minha-sessao","data":{"id":{"_serialized":"5511999990000@c.us"},"unreadCount":3}}`

`media`: `{"dataType":"media","sessionId":"minha-sessao","data":{"messageMedia":{"mimetype":"image/jpeg","data":"/9j/4AAQ...","filename":"3EB0A1B2C3D4.jpg"},"message":{ "...como message..." }}}`

### 2.4 WebSocket

- Ativado por `ENABLE_WEBSOCKET=true`. Caminho: `{BASE_PATH}/ws/{sessionId}` (padrão `/ws/{sessionId}`), upgrade só se a sessão existir no mapa de servidores.
- Envia o mesmo envelope `{dataType, data, sessionId}` para os mesmos eventos que o webhook, mas só `qr`, `message`, `media` e os eventos da lista `forward` (`sessions.js`). Não recebe comandos do cliente.
- Cliente atual: nenhum consumidor no `api/` (verificado por grep de `ws/`). Manter por compatibilidade, sem prioridade.

## 3. Mapeamento operação → whatsmeow

Fonte: pkg.go.dev de `go.mau.fi/whatsmeow` (versão lida: `v0.0.0-20261209130540-c9d56b97bb4c`, de 09/12/2026; a própria página avisa que não é a última). **[C]** = assinatura lida na página. **[V]** = a validar com `go doc` antes de codar (nome ou retorno vieram de resumo).

| Operação (rota do wwebjs) | whatsmeow | Estado | Obs. |
|---|---|---|---|
| `GET /session/start` | `NewClient(deviceStore, log)` + `ConnectContext(ctx)` [C] | parcial | `202` imediato; conexão em goroutine. Sessão sem device: `container.NewDevice()` (não grava até `Save`) [C] |
| `GET /session/qr` (e `/image`) | `GetQRChannel(ctx)` **antes** de `Connect()` [C]; itens `success`, `timeout`, `err-*` [C]; o exemplo usa o item `code` [V] | ok | QR gera a imagem no Go (`go-qrcode` ou equivalente) |
| `POST /session/requestPairingCode` | `PairPhone(ctx, phone, showPushNotification, clientType, displayName) (string, error)` [C args] | ok [V retorno] | `PairClientType` [C] |
| `GET /session/status` | `IsConnected()`, `IsLoggedIn()`, `Store.ID` [C] | ok | mapear para `CONNECTED`, `session_not_connected`, `session_not_found` |
| `GET /session/stop` | `Disconnect()` [C]; não emite evento | ok | mantém device; retira do mapa de sessões |
| `GET /session/restart` | `Disconnect()` + `ConnectContext` [C] | ok | |
| `GET /session/terminate` | `Logout(ctx)` [C]: envia unlink, desconecta e apaga o store local; se o unlink falhar, não desconecta | ok | ordem: `Logout` → limpar `session_map` e linhas próprias. Erro de unlink é erro de terminate |
| `GET /session/terminateInactive`, `terminateAll` | iteração no Manager; `Logout` para os pareados; `DeleteDevice` para os sem JID [C] | ok | |
| `GET /session/getSessions` | mapa do Manager | próprio | |
| `GET /session/getPageScreenshot` | — | sem suporte | sem browser; continua 501 |
| `GET /client/getClassInfo` | `Store.ID` (JID do device) [C]; nome do device `PushName` [V] | parcial | `sessionInfo.wid.user`, `pushname`, `platform` |
| `GET /client/getState` | `IsConnected` / `IsLoggedIn` [C] | ok | |
| `POST /client/sendMessage` (`string`) | `SendMessage(ctx, to, *waE2E.Message, extra...) (SendResponse, error)` [C]; `GenerateMessageID()` [C] | ok | resposta: ID e timestamp do `SendResponse` [V campos] |
| `POST /client/sendMessage` (`MessageMedia`) | `Upload(ctx, bytes, MediaType)` [C args] + `ImageMessage`/`AudioMessage`/`VideoMessage`/`DocumentMessage` [C campos] + `SendMessage` | ok | `ptt` = `AudioMessage.PTT`; `sendVideoAsGif` = `VideoMessage.GifPlayback` [V]; constantes `MediaImage`, `MediaAudio`… [V] |
| `POST /client/sendMessage` (`MessageMediaFromURL`) | baixar a URL no Go + `Upload` | parcial | nosso código; limite `MAX_ATTACHMENT_SIZE` |
| `POST /client/sendMessage` (`Location`, `Contact`, `Poll`) | `LocationMessage` [C campos], `ContactMessage` [C getter], `BuildPollCreation(name, options, selectable)` [C] | ok | o `api/` não usa (P1) |
| `POST /client/createGroup` | `CreateGroup(ctx, ReqCreateGroup) (*types.GroupInfo, error)` [C] | ok | |
| `GET /client/getChats`, `POST /chat/fetchMessages` | **sem API de lista**: tabelas `chats` e `messages` próprias, alimentadas por `events.Message`, `HistorySync` e app-state | parcial | depende do histórico (seção 4) |
| `POST /client/getChatById`, `POST /chat/getContact` | tabela `chats`; `GetGroupInfo` [C] para grupo | parcial | |
| `GET /client/getContacts`, `POST /client/getContactById` | `Store` de contatos (`events.Contact`, `events.PushName` [C tipos]) + `GetUserInfo(ctx, jids)` [C] | parcial | `ContactInfo` [C] existe (`Found`, `FullName`, `PushName`, `RedactedPhone`) |
| `POST /client/isRegisteredUser`, `getNumberId` | `IsOnWhatsApp(ctx, phones)` [C] | ok | |
| `POST /client/getProfilePicUrl`, `POST /contact/getProfilePicUrl` | `GetProfilePictureInfo(ctx, jid, params)` [C] | ok | |
| `POST /client/setStatus` | `SetStatusMessage(ctx, types.SetStatusInput)` [C nome] | ok [V tipo] | |
| `POST /client/archiveChat`, `unarchiveChat`, `muteChat`, `unmuteChat`, `pinChat`, `unpinChat` | app-state (`SendAppState` com builders de archive/mute/pin) [V nomes]; eventos `events.Archive`, `events.Mute`, `events.Pin` [C] | parcial | exige chaves de app-state. Emitir `chat_archived`, `chat_muted`, `chat_pinned` |
| `POST /client/markChatUnread`, `POST /chat/markUnread` | app-state mark-unread [V] | parcial | confirmar builder |
| `POST /client/sendSeen`, `POST /chat/sendSeen` | `MarkRead(ctx, ids, timestamp, chat, sender, receiptType)` [C nome/args] | ok | `sender` obrigatório em grupo |
| `POST /client/sendPresenceAvailable`, `sendPresenceUnavailable` | `SendPresence(ctx, types.Presence)` [C nome] | ok | constantes `PresenceAvailable/Unavailable` [V] |
| `POST /chat/sendStateTyping`, `sendStateRecording`, `clearState` | `SendChatPresence(ctx, jid, ChatPresenceComposing \| ChatPresencePaused, ChatPresenceMediaText \| ChatPresenceMediaAudio)` [C] | ok | |
| `POST /client/acceptInvite` | `JoinGroupWithLink(ctx, code) (types.JID, error)` [C] | ok | canal: não (P2) |
| `POST /client/getInviteInfo` | `GetGroupInfoFromLink(ctx, code)` [C nome] | parcial [V retorno] | |
| `POST /client/getBlockedContacts` | `GetBlocklist(ctx, dhash) (*types.Blocklist, error)` [C]; `Items` com `LID`, `PN`, `Active` [C] | ok | |
| `POST /contact/block`, `unblock` | `UpdateBlocklist(ctx, jid, action, dhash)` [C args]; ação `"block"` / `"unblock"` [C] | ok | |
| `POST /client/getContactLidAndPhone` | `Store.LIDs`: `GetPNForLID`, `GetLIDForPN` [C] | ok | `Client.StoreLIDPNMapping` [C] |
| `POST /client/syncHistory`, `POST /chat/syncHistory` | pedido sob demanda: `BuildHistorySyncRequest` + peer message [V]; resposta por `events.HistorySync` [C tipo] | parcial | `latest:true` e cooldown de 30 min viram regra do Go |
| `POST /client/searchMessages` | store próprio (`LIKE` ou FTS5) | próprio | |
| `POST /client/setDisplayName`, `setProfilePicture`, `deleteProfilePicture` | sem equivalente confirmado [V] | sem suporte? | se não houver, 501 |
| `GET /client/getWWebVersion` | versão embutida no módulo | informativo | |
| `POST /client/getCountryCode`, `getFormattedNumber`, `getContactDeviceCount`, `openChatWindow*`, `resetState`, `setBackgroundSync`, `setAutoDownload*` | — | sem suporte | continuam 501 |
| `POST /client/runMethod`, `chat|group|message/runMethod` | — | sem suporte | sem allowlist, não reproduzir; continuam 501 |
| `POST /client/getCommonGroups`, `getLabels`, `getLabelById`, `getChatLabels`, `getChatsByLabelId`, `addOrRemoveLabels`, `POST /chat/getLabels`, `changeLabels` | app-state de labels existe (`events.LabelEdit`, `LabelAssociationChat` [C]); escrita e API de consulta [V] | sem suporte por ora | o `api/` já trata 501 |
| `POST /client/*Channel*`, `GET /client/getChannels`, `POST /channel/*` | `GetSubscribedNewsletters`, `GetNewsletterInfo(WithInvite)`, `CreateNewsletter`, `Follow/UnfollowNewsletter`, `NewsletterToggleMute`, `GetNewsletterMessages`, `NewsletterMarkViewed`, `SendMessage` [C] | P2, parcial (fatia 4) | implementado o que o whatsmeow suporta (`internal/handlers/channel`); pesquisa, editar nome/descrição/foto/reações, apagar, admins, transferir e assinantes seguem 501. Postagem só texto |
| `POST /groupChat/addParticipants`, `removeParticipants`, `promoteParticipants`, `demoteParticipants` | `UpdateGroupParticipants(ctx, jid, changes, action)` [C args] | ok [V retorno] | |
| `POST /groupChat/getInviteCode` / `revokeInvite` | `GetGroupInviteLink(ctx, jid, reset bool) (string, error)` [C] | ok | `reset=true` = revoga |
| `POST /groupChat/leave` | `LeaveGroup(ctx, jid)` [C] | ok | |
| `POST /groupChat/setSubject` | `SetGroupName` [V] | ok [V] | |
| `POST /groupChat/setDescription` | `SetGroupTopic(ctx, jid, previousID, newID, topic)` [C args] | ok | `previousID`/`newID` vêm do grupo |
| `POST /groupChat/setInfoAdminsOnly` | `SetGroupLocked(ctx, jid, bool)` [C] | ok | |
| `POST /groupChat/setMessagesAdminsOnly` | `SetGroupAnnounce(ctx, jid, bool)` [C] | ok | |
| `POST /groupChat/setPicture`, `deletePicture` | `SetGroupPhoto` [V] | ok [V] | |
| `POST /groupChat/getGroupMembershipRequests`, `approve…`, `reject…` | solicitações de entrada [V nomes] | ok [V] | |
| `POST /groupChat/getClassInfo` | `GetGroupInfo(ctx, jid)` [C] | ok | |
| `POST /message/delete` | `RevokeMessage(ctx, chat, id)` [C nome]; `BuildRevoke(chat, sender, id)` [C] | ok | "para mim" = app-state [V] |
| `POST /message/react` | `BuildReaction(chat, sender, id, reaction)` [C] + `SendMessage` | ok | newsletter: `NewsletterSendReaction` |
| `POST /message/reply` | `SendMessage` com `ContextInfo` (quoted/stanzaId/participant) | ok | `ContextInfo` em `waE2E` [V campos] |
| `POST /message/forward` | `SendMessage` do proto guardado + `ForwardingScore` | parcial | precisa do proto original no store |
| `POST /message/edit` | `BuildEdit(chat, id, newContent)` [C] | ok | |
| `POST /message/downloadMedia`, `downloadMediaAsData` | `Download(ctx, msg)` [C] / `DownloadMediaWithPath` [C] | ok | precisa do proto da mídia no store; mídia expira |
| `POST /message/star`, `unstar` | app-state star (`events.Star` [C]) [V builder] | parcial | |
| `POST /message/getQuotedMessage`, `getMentions` | store próprio + `ContextInfo.MentionedJID` [V] | próprio | |
| `POST /message/getInfo`, `getOrder`, `getPayment`, `getReactions`, `getGroupMentions`, `getClassInfo` | — | sem suporte | 501 mantido |
| `POST /message/getPollVotes` | `DecryptPollVote` [C nome] + `MessageSecret` guardada | parcial (fatia 4) | precisa de `poll_secrets` |
| `POST /message/getContact` | `GetUserInfo` [C] | ok | |
| `POST /contact/getAbout` | `GetUserInfo` (campo de status) [V] | parcial | |

**Eventos do whatsmeow para o webhook** (para a fatia 3, seção 2):

| Evento whatsmeow [C] | dataType do Floume | Observação |
|---|---|---|
| `events.Message` | `message` (ao vivo ou histórico dentro da janela); `message_create` se `IsFromMe` e veio do eco da API | `ProtocolMessage` com revogação → `message_revoke_everyone`; edição → `message_edit`; `ReactionMessage` → `message_reaction` |
| `events.Message` com `Info.Edit` = `"7"` (SenderRevoke) ou `"8"` (AdminRevoke) | `message_revoke_everyone` | valores de `EditAttribute` [C] |
| `events.Message` com `Info.Edit` = `"1"` (MessageEdit) | `message_edit` | [C] |
| `events.Receipt` (`ReceiptType` em `types`) | `message_ack` | escala: enviado 1, entregue 2, lido 3, reproduzido 4, erro -1 |
| `events.QR` / itens do canal | `qr` | |
| `events.PairSuccess` | — | grava o JID em `session_map`; sem webhook |
| `events.Connected` | `authenticated` + `ready` | **implementado assim na fatia 2**, como o wwebjs atual: `authenticated` antes da conexão aberta faria o `api/` marcar a instância como conectada cedo demais |
| `events.LoggedOut` (`Reason`: 401 `LoggedOut`, 403 `MainDeviceGone`, 405 `ClientOutdated`, 406 `UnknownLogout`/banido, 402 `TempBanned` [C]) | `disconnected` com `reason` | 406 = suspeita de banimento: sinalizar |
| `events.Disconnected`, `events.StreamReplaced`, `events.ClientOutdated` [C] | `disconnected` / alerta | |
| `events.Archive`, `events.Mute`, `events.Pin` [C] | `chat_archived`, `chat_muted`, `chat_pinned` | fecha a lacuna de 2.2 |
| `events.UnreadCount`? | `unread_count` | [V existe?] |
| `events.HistorySync` [C] | `history_ready` (contagens, debounce) | `events.Offline*` para o fim do lote [C] |
| `events.JoinedGroup`, `events.GroupInfo`, `events.Picture` [C] | `group_join`, `group_leave`, `group_admin_changed` | o `api/` ainda não consome |
| `events.Contact`, `events.PushName` [C] | atualiza a tabela `contacts` | sem webhook |
| `events.Blocklist` [C] | — | |
| `events.CallOffer` e similares [C] | `call` | não tratar |
| `events.ChatPresence`, `events.Presence` [C] | — | sem webhook hoje |
| `events.LabelEdit` [C] | — | sem webhook hoje |

## 4. Lacunas e riscos

Legenda: **Hoje** = comportamento do Baileys atual. **Decisão** = o que a fatia implementa. "(confirmar)" = nome de API a validar no pkg.go.dev antes de codar.

| Tema | Hoje (Baileys) | whatsmeow | Risco / alternativa | Decisão proposta |
|---|---|---|---|---|
| Histórico (chats e mensagens antigas) | `messaging-history.set` + `fetchMessageHistory` ON_DEMAND, com `history_ready` em lote | `events.HistorySync` na conexão; pedido sob demanda por `BuildHistorySyncRequest` + envio como peer message (confirmar) | Sem pareamento, pedir full history dá `428` (decisão gravada). whatsmeow não guarda histórico: precisa de store próprio | Nada de full history antes do pareamento. Pedido sob demanda só após `ready`. Mensagens antigas nunca viram webhook `message` (regra gravada) |
| Mensagem ao vivo → webhook | `message` para id novo dentro de `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS` | `events.Message` | Eventos de histórico chegam no mesmo canal | Replicar a janela de idade na fatia 3 |
| Presença | `sendPresenceUpdate` no open, watchdog com ping `w:p` (socket zumbi de 29/11) | `SendPresence(PresenceAvailable/Unavailable)`, `SubscribePresence`; keep-alive interno (confirmar) | Socket zumbi pode voltar; o whatsmeow reconecta sozinho, mas sem garantir que o socket está vivo | Manter `markOnlineOnConnect` (available no `ready`). Watchdog: checar `IsConnected()` e reconectar; medir na fatia 2 |
| Digitando / gravando / limpar | `sendStateTyping`, `sendStateRecording`, `clearState` | `SendChatPresence(chat, ChatPresenceComposing \| ChatPresencePaused, ChatPresenceMedia*)` (confirmar) | Estado dura ~25 s no wwebjs | Mapear direto |
| Lido (`sendSeen`) | `chat.sendSeen` | `MarkRead(ids, timestamp, chat, sender, ReceiptTypeRead)` (confirmar) | Precisa do `sender` em grupo | Mapear direto |
| Ack de mensagem enviada | `message_ack` com escala 0..4 (status Baileys -1) | `events.Receipt` com tipo de recibo (confirmar); envio imediato vira ack 1 | Whatsmeow não emite "servidor" como recibo separado | Enviado = 1 no retorno do `SendMessage`; recibo `delivered` = 2; `read` = 3; `played` = 4; erro = -1 |
| Envio (texto, mídia, URL) | `sendMessage` por `contentType` (`string`, `MessageMedia`, `MessageMediaFromURL`) | `SendMessage(ctx, jid, *waE2E.Message)` + `Upload` (confirmar) | Thumbnail, duração e waveform de áudio; `ptt` = `AudioMessage.PTT`; `sendVideoAsGif` = `VideoMessage.GifPlayback`; `MessageMediaFromURL` precisa baixar a URL antes | Upload no Go; URL baixada com limite de `MAX_ATTACHMENT_SIZE` |
| Mídia recebida | `downloadMedia` no `message` com `hasMedia` | `Download(ctx, msg)` (confirmar) | Mídia expira no servidor; baixar logo ao receber (regra atual do `media` webhook) | Repetir: `media` webhook após `message` com `hasMedia` e tamanho dentro do limite |
| Editar / revogar / reagir | `editMessage`, `deleteMessage` (para todos), `react` | `BuildEdit`, `BuildRevoke`, `BuildReaction` (confirmar); recebidos como `events.Message` com `ProtocolMessage` e `ReactionMessage` | Reação recebida não tem evento próprio: precisa mapear no handler de mensagem | Recebido: `ProtocolMessage` REVOKE → `message_revoke_everyone`; EDIT → `message_edit`; `ReactionMessage` → `message_reaction` |
| LID / JID | `canonicalChatId` com `remoteJidAlt`/`participantAlt`; mensagem de LID com telefone alternativo sai com `from @c.us` (teste gravado) | `MessageInfo` com `Sender`, `SenderAlt`, `RecipientAlt`, `AddressingMode`; LID store para LID→PN (confirmar) | Mesmo contato como `@lid` e `@c.us` duplica chat no CRM | Port de `canonicalChatId` para Go, usando o LID store; `_data.lid` quando só houver LID |
| Pareamento por QR | `GET /session/qr` com QR da conexão | `client.GetQRChannel(ctx)` antes de `Connect()` (confirmar) | Credencial antiga não migra (todos re-parear) | QR é o caminho padrão |
| Pareamento por código | `requestPairingCode` (sem telefone: 400) | `PairPhone(ctx, phone, showPushNotification, PairClientType, displayName)` (confirmar) | Nome de cliente e ordem com o QR afetam o `428` | Só via `POST /session/requestPairingCode`; cliente conectado e sem sessão |
| Chats (lista) | `getChats` do store Baileys (chats do histórico) | Sem lista de chats no whatsmeow: montar de HistorySync, app-state e eventos | Chat só aparece depois do histórico | Tabela `chats` própria (seção 5) |
| Pesquisa de mensagens | `searchMessages` no store local | Nada pronto | Só pesquisa o que foi armazenado | `LIKE` ou FTS5 no store próprio |
| Arquivar / mutar / fixar / não lido | `chatModify` | `SendAppState` com `appstate.BuildArchive`, `BuildMute`, `BuildPin`, `BuildMarkChatAsRead` (confirmar); eventos `events.Archive`, `events.Mute`, `events.Pin` (confirmar) | Patch precisa das chaves de app-state (chegam após o pareamento); `lastMessageTimestamp` obrigatório no arquivar | Implementar os três e emitir `chat_archived`, `chat_muted`, `chat_pinned`. Fecha a lacuna de 2.2 |
| Contatos | `contacts` do store (`notify`, `name`, `verifiedName`, `lid`) | `Store.Contacts` (app-state e `events.Contact`/`events.PushName`) (confirmar) | Nome de contato vem em lotes | Tabela `contacts` própria, populada por events |
| Bloqueio | `updateBlockStatus` | `UpdateBlocklist(jid, BlocklistAction)` e `GetBlocklist` (confirmar) | — | Mapear direto |
| Número existe / foto de perfil | `onWhatsApp`, `profilePictureUrl` | `IsOnWhatsApp([]string)`; `GetProfilePictureInfo(jid, params)` (confirmar) | — | Mapear direto |
| Código do país / número formatado | `getCountryCode`, `getFormattedNumber`: 501 | Sem API; lógica local (ex.: `libphonenumber` em Go) | — | Continuam 501 até decisão |
| Grupos | criar, participantes, assunto, descrição, admins only, foto, convite, solicitações | `CreateGroup`, `UpdateGroupParticipants`, `SetGroupName`, `SetGroupTopic`, `SetGroupAnnounce` (= messages admins only), `SetGroupLocked` (= info admins only), `GetGroupInviteLink`, `ResetGroupInviteLink`, `JoinGroupWithLink`, `SetGroupPhoto`, `LeaveGroup`, solicitações de entrada (confirmar nomes) | `group_join`/`group_leave`/`group_admin_changed` não são consumidos pelo `api/` | Mapear direto; eventos de grupo seguem como hoje |
| Enquetes | criar: `Poll` (api não usa); votos: `getPollVotes` 501 | `BuildPollCreation`; votos chegam como `PollUpdateMessage` e descriptografam com a `MessageSecret` (`DecryptPollVote`, confirmar) | Precisa persistir a `MessageSecret` da enquete | Criar enquete na P1. Votos: fatia 4, com store de secrets |
| Canais / newsletter | 501 em tudo | API de newsletter (`CreateNewsletter`, `GetNewsletterInfo`, `FollowNewsletter`, reação) [C] | Não é usado pelo `api/`; API não-oficial | Fatia 4: o que o whatsmeow suporta foi implementado; o resto segue 501. Canal não entra na lista de conversas nem gera webhook |
| Labels (etiquetas Business) | 501 | Via app-state (`LabelEdit`/associações), confirmar | Só contas Business; o `api/` já trata 501 | Manter 501; não bloqueia cutover |
| Status (recado / About) | `setStatus` | `SetStatusMessage(msg)` (confirmar) | Stories de terceiros não são expostas hoje | `setStatus` → `SetStatusMessage` |
| Nome de exibição / foto própria | `setDisplayName`, `setProfilePicture` (sem uso pelo `api/`) | Sem equivalente confirmado | — | P1; se não houver API, 501 |
| Chamadas | `call` só repassado | `events.CallOffer` e similares | Sem uso pelo CRM | Não tratar (repassar `call` como hoje) |
| Versão do WhatsApp Web | `getWWebVersion` | Versão embutida no módulo (`go.mod`) | Só informativo | Retornar a versão do whatsmeow/WA embutida |
| Eventos de cliente desatualizado | — | `events.ClientOutdated` | Sem atualização, WA recusa conexão | Logar em nível `error` e marcar sessão para alerta |
| Remoção de sessão | `terminate` faz logout e apaga `baileys-<id>` | `Logout(ctx)` envia o unlink, desconecta e apaga o store local [C]; `DeleteDevice` do container só para device sem JID [C] | Apagar o device sem logout deixa o celular com sessão ativa; se o unlink falhar, `Logout` não limpa nada | Logout primeiro; se o unlink falhar, devolver erro e não apagar; depois limpar linhas próprias do `session_id` |

**Riscos gerais**: whatsmeow e Baileys são bibliotecas não oficiais; ambos são suscetíveis a mudança de protocolo e banimento. Trocar de motor não muda esse risco. Versão do whatsmeow fica pinada no `go.mod` e a atualização vira item de manutenção com teste de fumaça.

**IDs de mensagem**: os IDs são os mesmos do protocolo WhatsApp (`3EB0...`), então mensagens já gravadas pelo Baileys continuam referenciáveis pelo `api/` depois do cutover, desde que o chat seja o mesmo (`@c.us` ou `@lid`).

## 5. Layout Go, armazenamento e variáveis de ambiente

### 5.1 Layout de pacotes (proposto)

```
wwebjs/whatsmeow/
  go.mod                         módulo local; versão de Go = a exigida pelo whatsmeow (confirmar)
  cmd/server/main.go             lê config, abre store, sobe HTTP, shutdown gracioso (fecha sessões)
  internal/config/               env (nomes da seção 5.3)
  internal/session/              Manager: mapa sessionId → Session, lock por sessão, start/stop/restart/terminate, estado e QR
  internal/store/                sqlstore do whatsmeow + tabelas próprias (session_map, chats, messages, contacts, poll_secrets)
  internal/server/               net/http (ServeMux com padrões "POST /client/sendMessage/{sessionId}") + middlewares
  internal/handlers/session/     espelho de sessionController.js
  internal/handlers/client/      espelho de clientController.js (o maior: 2287 linhas no JS)
  internal/handlers/chat/        espelho de chatController.js
  internal/handlers/groupchat/   espelho de groupChatController.js
  internal/handlers/message/     espelho de messageController.js
  internal/handlers/contact/     espelho de contactController.js
  internal/handlers/channel/     espelho de channelController.js (todo 501 até decisão, P2)
  internal/serialize/            whatsmeow → JSON do whatsapp-web.js (espelho de src/baileys/serialize.js)
  internal/jid/                  @c.us ↔ s.whatsapp.net, @lid, @g.us, @broadcast, @newsletter; LID → PN
  internal/events/               events.* → { dataType, data } (espelho de initializeEvents em sessions.js)
  internal/webhook/              POST com x-api-key e fila limitada; falha só loga (igual ao atual)
  internal/ws/                   /ws/{sessionId} com upgrade e envelope igual ao webhook
  internal/media/                upload, download, thumbnail, duração e waveform quando necessário
```

Biblioteca HTTP: `net/http` da stdlib (Go 1.22+ tem roteamento com método e path). Evita dependência de router. Rate limit: `golang.org/x/time/rate` por IP (equivale a `express-rate-limit` com `RATE_LIMIT_MAX`/`RATE_LIMIT_WINDOW_MS`).

### 5.2 Armazenamento

**Recomendação: um único SQLite** em `${SESSIONS_PATH}/whatsmeow.db`, com WAL e uma conexão de escrita. Contém:

- O container do sqlstore do whatsmeow (um device por sessão do Floume).
- Tabela `session_map (session_id PK, jid NULL, created_at, updated_at)`: liga o `sessionId` do Floume ao JID do device. O JID só existe depois do `PairSuccess`; devices sem JID depois de N minutos são apagados na inicialização (equivale ao `terminateInactive`).
- Tabelas próprias de histórico (o whatsmeow não guarda chats nem mensagens): `chats`, `messages` (JSON serializado por mensagem, índice por `(session_id, chat_id, ts)`), `contacts`, `poll_secrets`. Limites por chat herdados de `BAILEYS_STORE_MAX_MESSAGES_PER_CHAT` e `BAILEYS_STORE_PERSIST_MESSAGES_PER_CHAT`.

Por que único e não um arquivo por sessão: um arquivo para backup e para limpeza, uma conexão de escrita e menos handles. Quem quiser isolamento de falha ou de lock escolhe `whatsmeow-<sessionId>.db`, com custo de N conexões e migração por arquivo. Revisar se passar de ~50 sessões ou aparecer contenção de lock.

Driver: a godoc do sqlstore [C] mostra `sqlstore.New(ctx, "sqlite3", ...)` com `mattn/go-sqlite3` (CGO). Para evitar CGO no build de produção, a hipótese é abrir o banco com um driver pure Go (`modernc.org/sqlite`, nome do driver `sqlite`) e passar o `*sql.DB` por `sqlstore.NewWithDB(db, "sqlite3", log)` [C assinatura]. **Confirmado na fatia 2** (`internal/store/store_test.go`): migração, gravação, leitura e remoção de device funcionam com o driver pure Go, e o binário compila com `CGO_ENABLED=0`. O DSN usa `foreign_keys(1)` (exigido pelo `Upgrade`), WAL, `busy_timeout` e `_txlock=immediate`.

Atenção (godoc [C]): `NewWithDB` **não** roda `Upgrade` sozinho. Chamar `container.Upgrade(ctx)` no start, senão as tabelas do whatsmeow não existem.

Pasta `sessions/` é estado de produção: não apagar. As pastas `baileys-<id>/` não são lidas pelo Go. A limpeza delas fica para depois do cutover, com backup antes.

### 5.3 Variáveis de ambiente

Regra: **mesmos nomes** de hoje, para não mudar o `.env` de produção no cutover. Nomes `BAILEYS_*` ficam como estão nas fatias 2 a 4 e são documentados como legado. Renomear para `WHATSMEOW_*` é opcional e fica para depois do cutover, com alias.

| Variável | Uso no Go | Padrão |
|---|---|---|
| `PORT` | porta HTTP (produção 7118, via PM2) | `3000` |
| `ENV_PATH` | arquivo `.env` a carregar | `.env` |
| `SESSIONS_PATH` | pasta do `whatsmeow.db` | `./sessions` |
| `API_KEY` | valida `x-api-key` nas rotas e é enviada nos webhooks | vazio = sem checagem |
| `BASE_WEBHOOK_URL` | webhook padrão | — |
| `<SESSIONID>_WEBHOOK_URL` | webhook por sessão (mesma regra de nome em maiúsculas) | — |
| `ENABLE_WEBHOOK` | liga/desliga webhook | `true` |
| `DISABLED_CALLBACKS` | lista de dataType separada por `\|` | vazio |
| `ENABLE_WEBSOCKET` | liga `/ws/{sessionId}` | `false` |
| `BASE_PATH` | prefixo de rota e de WebSocket | `/` |
| `TRUST_PROXY` | confia em `X-Forwarded-*` | `false` |
| `RATE_LIMIT_MAX`, `RATE_LIMIT_WINDOW_MS` | rate limit | `1000` / `1000` |
| `LOG_LEVEL` | nível de log | `info` |
| `MAX_ATTACHMENT_SIZE` | limite para baixar mídia no webhook `media` | `10000000` |
| `SET_MESSAGES_AS_SEEN` | marca como lida ao receber (com atraso de 1 s) | `false` |
| `AUTO_START_SESSIONS` | reinicia sessões pareadas ao subir | `true` |
| `ENABLE_SWAGGER_ENDPOINT`, `ENABLE_LOCAL_CALLBACK_EXAMPLE` | docs e exemplo de callback | `false` |
| `BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS` | idade máxima de mensagem do histórico que vira webhook | `900` (`-1` sem limite, `0` nunca) |
| `BAILEYS_HISTORY_READY_DEBOUNCE_MS` | debounce do `history_ready` em sessão já pareada | `5000` |
| `BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS` | espera do histórico sob demanda | `15000` |
| `BAILEYS_STORE_MAX_MESSAGES_PER_CHAT`, `BAILEYS_STORE_PERSIST_MESSAGES_PER_CHAT` | limites do store de mensagens | `500` / `200` |
| `BAILEYS_INBOUND_SILENCE_MS` | derruba sessão conectada que não recebe nada por esse tempo | `7200000` |
| `BAILEYS_KEEP_ALIVE_INTERVAL_MS`, `BAILEYS_CONNECT_TIMEOUT_MS`, `BAILEYS_DEFAULT_QUERY_TIMEOUT_MS` | timeouts de conexão e consulta (viram `context` no Go) | `30000` / `60000` / `60000` |
| `BAILEYS_PROBE_INTERVAL_MS`, `BAILEYS_PROBE_TIMEOUT_MS`, `BAILEYS_PROBE_MAX_FAILURES` | watchdog de socket zumbi | `90000` / `20000` / `2` |
| `BAILEYS_SYNC_FULL_HISTORY` | **regra**: sem pareamento não pedir full history. Padrão atual é `true`: no Go, default `false` e só após `ready` | `false` (proposto) |

Descartadas no Go: `BAILEYS_FETCH_LATEST_VERSION` (a versão WA vem do `go.mod`, atualizada por manutenção), `BAILEYS_LOG_LEVEL` (usar `LOG_LEVEL`), `WWEBJS_BROWSER_MARKER` e `CLEANUP_ORPHAN_BROWSERS_ON_STARTUP` (eram do Chrome).

### 5.4 Processo e deploy (impacto no cutover)

- Hoje: PM2 `crm-wwebjs-api` roda `node server.js` em `/root/painel-lt-wwebjs-api`, porta 7118. Deploy: `git pull`, `npm install`, `pm2 restart`.
- Com Go: o deploy passa a ter `go build -o bin/wwebjs-whatsmeow ./cmd/server` e o PM2 aponta para o binário. Exige Go no Server 2 e mudança no script do PM2 e no `package.json`. `Dockerfile` e `docker-compose.yml` do repo também precisam de ajuste (ou saem do repo).
- Cutover: as sessões Baileys não migram. Cada número faz QR de novo. Antes do corte, avisar o dono e o CRM (estado `WAITING_QR` para todas as instâncias). Backup de `sessions/` antes.

## 6. Fatias (critério de aceite por fatia)

Alinhado ao `PLANO.md` da conversa. Cada fatia só começa com o anterior verde.

1. **Contrato e mapeamento** (este arquivo). Aceite: tabela de 149 rotas, eventos com JSON, decisões da seção 4 registradas.
2. **Go base: sessões, QR e webhooks**. Aceite: `go version` ok; `go test ./...`; `POST /session/start` → QR via `GET /session/qr/:id` → webhook `qr` → pareamento real → `authenticated`/`ready` no webhook; `terminate` remove a credencial da sessão; `status` com as mesmas strings de 1.1.
3. **Go mensagens e mídia**. Aceite: `client/sendMessage` com `string`, `MessageMedia`, `MessageMediaFromURL`; `message`, `message_ack`, `message_reaction`, `message_edit`, `message_revoke_everyone` no formato de 2.3; testes equivalentes aos de `tests/baileys.test.js` (envio, eco único, LID→`@c.us`, grupo com `author`, ack 0..4).
4. **Go chats, contatos, grupos e canais**. Aceite: P0 de `chat`, `groupChat`, `contact` sem 501 onde houver API; `getChats`/`fetchMessages` lendo o armazenamento da seção 5.
5. **Cutover**: remover Baileys (`package.json`, `src/baileys/`, `tests/baileys.test.js`), trocar o processo PM2 e documentar.

## 7. Pendências imediatas

Atualização do cutover (11/12/2026): as rotas de conta e conexão em `/client` foram implementadas (as quatro P0 que faltavam), o Baileys saiu e o procedimento de produção está em `deploy-producao.md`. Os itens abaixo ficam como registro. Continuam abertos: instalar Go no Server 2, parear de verdade com um número de teste antes do corte e decidir com o dono o aviso de repareamento aos clientes.


- **Instalar Go 1.26+ no servidor** (`go version` não existe hoje; o `go.mod` do whatsmeow exige 1.26.0). A fatia 2 usou um toolchain temporário; QA, build e produção dependem da instalação.
- Pareamento real com um número de teste (QR lido e código de pareamento): a fatia 2 só validou até o QR sair.
- Validar com `go doc` os itens marcados **[V]** na seção 3 (retornos e nomes vindos de resumo). Os itens **[C]** já foram lidos na página do pkg.go.dev.
- Fatia 3 (mensagens) entregue em 11/12/2026 (`docs/tecnicos/whatsmeow.md`, seção Mensagens). Diferenças de contrato no Go: erro inesperado das rotas de mensagem responde código curto (`message_send_failed`, `media_upload_failed`, `media_download_failed`, `media_url_download_failed`, `operation_failed`) em vez do texto interno; `getMentions` e `runMethod` respondem 501; `delete` sem `everyone` não some do celular. Ficam para a fatia 4: `/chat/fetchMessages` (sobre `messaging.Service.List`), `getMentions`, `getPollVotes` e `syncHistory` sob demanda.
- Decidir com o dono o aviso de re-pareamento: todas as sessões precisam de QR de novo no cutover.
- Decidir o destino dos handlers de `chat_muted`/`chat_pinned`/`chat_unarchived` que o ingest já trata mas nenhum emissor produz: a fatia 4 os emite via app-state, e o `api/` não muda.
