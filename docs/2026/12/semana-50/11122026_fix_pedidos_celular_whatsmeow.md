# Fix: pedidos de histórico ao celular só por ação do usuário (whatsmeow)

## Problema
O iPhone do dono (instância `f28787ad-6fc7-4f78-a2da-1a5cbcc3900b`, já no whatsmeow) passou a mostrar
repetidamente "Syncing with WhatsApp on Google Chrome (macOS) stopped. Open WhatsApp to resume". O WhatsApp
Web de verdade não causa isso.

## Causa
- No whatsmeow, cada pedido `HISTORY_SYNC_ON_DEMAND` sai com `push_priority=high_force` e
  `privacy_sensitive=1` (`send.go` da lib). Isso acorda o iPhone; bloqueado, ele não termina e mostra o aviso.
- O serviço Go pedia histórico ao celular sozinho: `FetchMessages` chamava `SyncHistory` quando `limit` era
  maior que o guardado, e o `POST /chat/syncHistory` aceitava qualquer chamada (inclusive as automáticas do
  api: history_ready, inbox, abrir chat, crons).
- Mídia que voltava 403/404/410 era baixada de novo a cada tentativa (dezenas de 403 na mesma mensagem).

## Mapa dos pedidos ao celular (`internal/`)
| Onde | O que envia | Situação |
|---|---|---|
| `chatstore/history.go` `SyncHistory` | `BuildHistorySyncRequest` + `SendPeerMessage` (high_force) | único ponto de histórico; agora exige ação do usuário e tem teto por sessão |
| `session/appstate.go` `requestAppStateRecovery` | `BuildAppStateRecoveryRequest` | já limitado a 1x/30 min por coleção; conferido, sem mudança |
| `BuildUnavailableMessageRequest`, `ManualHistorySync`, `SendMediaRetryReceipt` | não são usados no serviço | nada a fazer; mídia expirada não pede reenvio ao celular |

## O que mudou
- **`internal/chatstore/messages.go`**: `FetchMessages` só lê o banco local (`wm_messages`). Nunca pede
  histórico ao celular, nem com `limit` maior que o guardado.
- **`internal/handlers/chat/chat.go`**: `POST /chat/syncHistory` e `/client/syncHistory` aceitam o campo
  opcional `userInitiated` (bool). Sem ele, `false`, `null` ou valor que não seja o booleano `true`, o handler
  responde 200 `{"success":true,"pending":false,"reason":"history_sync_skipped_not_user","message":"history_sync_skipped_not_user"}`
  sem tocar no celular. Com `true`, segue o fluxo antigo (`count`, `latest`, 422 `history_sync_not_connected`,
  cooldown de 30 min por chat canônico).
- **`internal/chatstore/history.go` + `service.go`**: teto global por sessão para os pedidos que chegam a sair:
  mínimo de 10 s entre dois pedidos e no máximo 20 por hora (janela deslizante, `peerRequests` em
  `sessionState`). Acima disso devolve 200 `{"success":true,"pending":false,"reason":"history_sync_cooldown","scope":"session"}`
  sem enviar. Pedido que falha no envio devolve a reserva (não gasta o teto), como já fazia com o cooldown por chat.
- **`internal/messaging/media_negcache.go`**: cache negativo de 6 h por mensagem (`sessão/idDaMensagem`) para
  download que voltou 403, 404, 410 ou `ErrNoURLPresent`. Vale para o webhook `media` e para `DownloadMedia`
  (HTTP, que continua respondendo 500 `media_download_failed`). Erro passageiro (rede, timeout) não entra no
  cache. Não há pedido de reenvio de mídia ao celular.
- **App state** (`internal/session/appstate.go`): conferido, sem mudança. O limite de 1x/30 min por coleção
  (`appStateRepair`) vive na `Session`, que sobrevive às reconexões do mesmo processo. A conferência de um
  minuto após conectar usa `onlyIfNotSynced`: coleção já sincronizada não gera tráfego nem pedido. Só um
  restart do processo zera o limite.

## Contrato (combinar com o api)
- Campo novo e opcional no corpo de `POST /chat/syncHistory` e `/client/syncHistory`: `userInitiated: boolean`.
- O api deve mandar `userInitiated: true` **somente** no rolar-para-cima / botão de carregar mais antigas.
  Os caminhos automáticos (history_ready, inbox, abrir chat, crons) não devem mandar o campo; se mandarem,
  continuam recebendo sucesso sem pedido ao celular.
- Efeito colateral até o api ser ajustado: enquanto o api não enviar `userInitiated:true`, o botão de subir a
  conversa não puxa histórico novo do celular (responde `history_sync_skipped_not_user`).
- Nenhuma rota, webhook ou schema mudou; só a resposta 200 ganhou os `reason`s acima.

## Como conferir
- `cd whatsmeow && go vet ./... && go test -count=1 ./...`
- Testes novos: `TestFetchMessagesNeverAsksThePhone`, `TestSyncHistorySessionCapLimitsRequestsToThePhone`
  (`internal/chatstore`), `TestSyncHistoryWithoutUserInitiatedNeverAsksThePhone` (`internal/handlers/chat`) e
  `TestMediaGoneIsNotDownloadedAgain` (`internal/messaging`).
- Em produção, depois do rebuild: `curl -X POST .../chat/syncHistory/<id> -d '{"chatId":"..."}'` deve voltar
  `history_sync_skipped_not_user` e o iPhone não deve receber push.

## Para valer em produção
Rebuild do binário (`scripts/build.sh --test`) e `pm2 restart crm-wwebjs-api`; sessões não precisam de QR novo.
Nada foi reiniciado nesta entrega.
