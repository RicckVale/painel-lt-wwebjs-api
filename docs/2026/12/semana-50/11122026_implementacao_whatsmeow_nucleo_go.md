# Implementação: núcleo do serviço Go sobre whatsmeow

## Problema
A migração do Baileys para o whatsmeow precisava da base do serviço novo: sem ela não há onde plugar mensagens, chats, contatos e grupos. O contrato pedia a mesma API HTTP, os mesmos webhooks e o mesmo WebSocket do wwebjs atual.

## O que mudou
Novo módulo Go em `whatsmeow/` (o código Node não foi tocado e segue sendo o de produção):

- `internal/config`: lê as mesmas variáveis do `.env` atual, com a semântica do `config.js` (`parseInt`, booleanos, `.env` que não sobrescreve o ambiente).
- `internal/store`: um SQLite só, `<SESSIONS_PATH>/whatsmeow.db`, com o sqlstore do whatsmeow e a tabela `session_map` (sessionId do Floume → JID do device).
- `internal/session`: `Manager` com start, stop, restart, terminate, flush, status, QR em texto e pareamento por código; reconexão; restauração das sessões pareadas no boot; watchdog.
- `internal/webhook` e `internal/ws`: entrega dos eventos no formato do contrato.
- `internal/events`: nomes dos eventos, payloads e serializador básico de `message`, `message_create` e `message_ack`.
- `internal/server` + `internal/handlers`: registro de rotas extensível, middlewares iguais aos do `middleware.js` e as rotas `/ping`, `/localCallbackExample` e `/session/*`.
- `cmd/server`: ponto de entrada.

Regras e decisões estão em `docs/tecnicos/whatsmeow.md`. As principais:

- `authenticated` e `ready` saem juntos na conexão aberta, como hoje.
- Webhook sem assinatura e sem retentativa, com `x-api-key`, igual ao atual.
- Terminate de sessão conectada só apaga a credencial se o logout no WhatsApp der certo.
- O texto do QR agora é uma URL `https://wa.me/settings/linked_devices#...` (formato do whatsmeow). O `api/` trata como texto opaco.

## API e banco
- Rotas novas no serviço Go, com os mesmos caminhos e respostas do Node: `GET /ping`, `POST /localCallbackExample`, `GET /session/{getSessions, start, stop, status, qr, qr/:id/image, restart, terminate, terminateInactive, terminateAll, getPageScreenshot}` e `POST /session/requestPairingCode/:id`.
- Mudança de contrato: nas respostas de erro 422/500 dessas rotas, o campo `error` passa a ser um código curto (`session_start_failed`, `session_terminate_failed`…) em vez da mensagem interna do erro.
- Banco novo: `whatsmeow.db` na pasta de sessões, com as tabelas `whatsmeow_*` (criadas pelo próprio whatsmeow) e `session_map (session_id, jid, created_at, updated_at)`. Nada muda no MariaDB do CRM. As pastas `baileys-<id>/` não são lidas nem apagadas.
- Variáveis de ambiente: nenhuma nova. `ALLOWED_ORIGINS` já existia no `app.js`.

## Validação
Toolchain: go1.27.5 oficial, baixado numa pasta temporária do terminal (Go não está instalado no Server 2).

- `go vet ./...`: sem avisos.
- `go test -race -count=1 ./...`: todos os pacotes passaram (config, events, handlers/health, handlers/session, server, session, store, webhook).
- `CGO_ENABLED=0 go build ./cmd/server`: compila (binário de ~28 MB).
- `WHATSMEOW_LIVE_TEST=1 go test ./internal/server -run TestLiveSessionQR -v`: passou. Abre uma sessão real contra o WhatsApp sem parear e confere start (202), status `UNPAIRED`, QR em texto e em PNG, webhook `qr` com `x-api-key`, `getSessions`, terminate e status `session_not_found`.
- Os testes de auth e de webhook falham quando a checagem da chave ou o header são removidos (conferido e revertido).

Não validado: pareamento real com um celular (QR lido e código de pareamento), `ready` após parear, logout de sessão conectada e reconexão após queda de rede. Precisam de um número de teste.

## Pendente
- Instalar Go 1.26 ou superior no Server 2 (QA, build e produção).
- Pareamento real com número de teste antes de seguir para o cutover.
- Fatia de mensagens: envio, webhook `media`, reação, edição, revogação, `history_ready`, recibos de grupo.
- Fatia de chats, contatos e grupos.
- Cutover: processo PM2, Dockerfile, swagger (`ENABLE_SWAGGER_ENDPOINT` ainda não serve nada no Go) e aviso de re-pareamento.
