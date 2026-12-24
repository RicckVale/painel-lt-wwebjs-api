# Fix: não suprimir notificações push no iPhone ao conectar (whatsmeow)

## Problema
Ao conectar ou reconectar uma sessão no whatsmeow, o serviço enviava `types.PresenceAvailable` automaticamente. Isso mantinha o aparelho vinculado marcado como ativo ("online"), fazendo o servidor do WhatsApp suprimir notificações push no iPhone do dono.

## Causa
Em `whatsmeow/internal/session/session.go` (`onConnected`), `SendPresence(ctx, types.PresenceAvailable)` era chamado incondicionalmente a cada conexão aberta. Nenhum outro caminho do serviço envia `PresenceAvailable` automaticamente (a rota `POST /client/sendPresenceAvailable/:id` existe apenas para chamada explícita e o `api/` não a aciona; `SET_MESSAGES_AS_SEEN` já tem padrão `false`).

## O que mudou
- **`whatsmeow/internal/config/config.go`** e **`.env.example`**: adicionada a variável `MARK_ONLINE_ON_CONNECT` (`Config.MarkOnlineOnConnect`), com padrão **`false`**, seguindo o padrão de `SET_MESSAGES_AS_SEEN`.
- **`whatsmeow/internal/session/session.go`**: em `onConnected()`, `SendPresence(ctx, types.PresenceAvailable)` agora só é enviado quando `MarkOnlineOnConnect` está `true`. Quando `false` (padrão), nenhuma presença é enviada ao conectar.
- **Testes**:
  - `whatsmeow/internal/config/config_test.go`: valida o padrão `false` e leitura de `MARK_ONLINE_ON_CONNECT=true`.
  - `whatsmeow/internal/session/manager_test.go`: `TestConnectedPresenceFollowsMarkOnlineOnConnect` valida com fake `sendPresence` que `onConnected` não envia presença quando `false` e envia `PresenceAvailable` quando `true`.

## Riscos e validação pendente
- **Risco conhecido (histórico de 08/12 no Baileys, semana-49):** no motor Baileys anterior, conectar sem presença `available` fez o WhatsApp deixar de empurrar mensagens ao vivo para o companion. No whatsmeow o comportamento pode ser diferente, mas **ainda não foi validado em produção**.
- **Rollback rápido:** caso as mensagens ao vivo parem de chegar no CRM sem presença inicial, basta definir `MARK_ONLINE_ON_CONNECT=TRUE` no `.env` do serviço e reiniciar o processo, sem necessidade de novo deploy.
- **Pendente:** validar em produção com iPhone pareado que (1) mensagens novas chegam normalmente no CRM e (2) as notificações push continuam chegando no iPhone.

## Como conferir
- `cd whatsmeow && go test -p 2 ./... && go vet ./...`
