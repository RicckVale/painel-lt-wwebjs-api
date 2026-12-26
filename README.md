# Serviço WhatsApp do Floume (whatsmeow)

API REST do WhatsApp não oficial do Floume. O motor é o [whatsmeow](https://github.com/tulir/whatsmeow), em Go. Fala direto com o WhatsApp pelo protocolo multi-device, sem Chrome e sem Node.

Desde 11/12/2026 este é o único motor. O Baileys (Node) foi removido. Para voltar a ele, faça rollback para a tag anterior: ver [Deploy em produção](docs/tecnicos/deploy-producao.md).

O serviço mantém a API HTTP, os webhooks e o WebSocket do wwebjs-api original. Por isso o backend do CRM (`api/`, módulo WWEBJS) e o front não mudaram. O contrato está em [`docs/tecnicos/whatsmeow-contrato.md`](docs/tecnicos/whatsmeow-contrato.md) e a arquitetura em [`docs/tecnicos/whatsmeow.md`](docs/tecnicos/whatsmeow.md).

## Estrutura

| Caminho | O que é |
|---|---|
| `whatsmeow/` | serviço Go (`cmd/server` e `internal/*`), módulo próprio com `go.mod` |
| `scripts/build.sh` | compila `whatsmeow/bin/wwebjs-whatsmeow` (com `--test`: gofmt, vet e testes antes) |
| `scripts/contract-p0.mjs` | teste de contrato das rotas P0 contra o binário (Node 20+, sem dependências) |
| `ecosystem.config.cjs` | processo PM2 `crm-wwebjs-api` de produção (binário na porta 7118) |
| `Dockerfile`, `docker-compose.yml` | imagem estática (distroless), para quem usa Docker. A produção não usa. |
| `swagger.json` | referência das rotas, herdada do wwebjs-api. O serviço Go não a serve. |
| `.env.example` | variáveis de ambiente (os nomes `BAILEYS_*` são legado e continuam valendo) |

## Rodar localmente

Requer Go 1.26 ou superior (exigência do whatsmeow).

```bash
cp .env.example .env                # ajuste API_KEY e BASE_WEBHOOK_URL
scripts/build.sh                    # gera whatsmeow/bin/wwebjs-whatsmeow
./whatsmeow/bin/wwebjs-whatsmeow    # lê ./.env e grava ./sessions/whatsmeow.db
```

Para parear um número: `GET /session/start/<id>` e depois `GET /session/qr/<id>/image`, ou o webhook `qr`. A alternativa ao QR é `POST /session/requestPairingCode/<id>` com `{"phoneNumber":"55..."}`.

## Testes

```bash
scripts/build.sh --test                 # gofmt, go vet, go test e build
node scripts/contract-p0.mjs            # 61 rotas P0: x-api-key, rota existe, 422, sessão inexistente
node scripts/contract-p0.mjs --live     # também abre uma sessão real sem parear (start, QR, terminate)
node scripts/contract-p0.mjs --url http://127.0.0.1:7118 --key "$API_KEY"   # contra um serviço no ar
```

O teste `whatsmeow/internal/server/contract_test.go` confere se as 149 rotas da tabela do contrato estão registradas.

## Produção

Server 2, sem Docker. O PM2 `crm-wwebjs-api` roda o binário na pasta `/root/painel-lt-wwebjs-api`, porta 7118 (público em https://crmwwebjs.opsyn.com.br). A pasta `sessions/` é estado de produção e não deve ser apagada.

Deploy do dia a dia:

```bash
git pull && scripts/build.sh && pm2 restart crm-wwebjs-api
```

A primeira troca (Baileys → whatsmeow) exige instalar Go, trocar o processo PM2 e parear todos os números de novo por QR. O rollback é feito pela tag anterior. Tudo isso está em [`docs/tecnicos/deploy-producao.md`](docs/tecnicos/deploy-producao.md).

## WebSocket

Com `ENABLE_WEBSOCKET=TRUE`, `ws://<host>/ws/<sessionId>` recebe os mesmos eventos do webhook (`{dataType, data, sessionId}`). Proxy reverso e `BASE_PATH`: ver [`REVERSE_PROXY_SETUP.md`](REVERSE_PROXY_SETUP.md).

## Aviso

Este projeto não é afiliado ao WhatsApp. Clientes não oficiais podem ter o número bloqueado. Use por sua conta e risco.

## Licença

MIT, herdada do [wwebjs-api](https://github.com/avoylenko/wwebjs-api) (ver `LICENSE.md`). O whatsmeow é MPL-2.0: alteração em arquivo dele precisa ser publicada; usar como dependência, não.

<!-- arquivista:inicio -->
<!-- Bloco mantido pelo Arquivista da Orquestra: edite fora dos marcadores; o que estiver aqui dentro é reescrito. -->

## Como rodar
- API REST do WhatsApp em Go com [whatsmeow](https://github.com/tulir/whatsmeow), sem Chrome e sem Node (o Baileys saiu em 11/12/2026). Requer Go 1.26+.
- Copie `.env.example` para `.env`, compile com `scripts/build.sh` e execute `./whatsmeow/bin/wwebjs-whatsmeow`. O binário lê `./.env` e grava em `./sessions/whatsmeow.db`.

## Como testar e fazer build
- `scripts/build.sh` compila; com `--test` também roda `go vet ./...` e `go test -count=1 ./...`.
- Só os testes: `cd whatsmeow && go test -p 2 ./... && go vet ./...`.
- Contrato HTTP: `node scripts/contract-p0.mjs` (rotas P0). `--live` abre uma sessão de verdade, e `--url` com `--key` testam um serviço já no ar.
- `whatsmeow/internal/server/contract_test.go` confere as 149 rotas do contrato.

## Deploy e infra
- Produção no Server 2, sem Docker: processo PM2 `crm-wwebjs-api` (`ecosystem.config.cjs`) em `/root/painel-lt-wwebjs-api`, porta 7118, público em https://crmwwebjs.opsyn.com.br (Caddy). Guia: `docs/tecnicos/deploy-producao.md`.
- Atualiza com `git pull && scripts/build.sh && pm2 restart crm-wwebjs-api`. A pasta `sessions/` é estado de produção: não apague.
- `Dockerfile` e `docker-compose.yml` geram imagem distroless, mas não são usados em produção.
- Variáveis (só os nomes, de `.env.example`): `PORT`, `API_KEY` (chave das chamadas), `BASE_WEBHOOK_URL` (destino dos eventos), `ENABLE_WEBHOOK`, `ENABLE_WEBSOCKET`, `DISABLED_CALLBACKS`, `SET_MESSAGES_AS_SEEN`, `MARK_ONLINE_ON_CONNECT`, `AUTO_START_SESSIONS`, `SESSIONS_PATH`, `BASE_PATH`, `TRUST_PROXY`, `RATE_LIMIT_MAX`, `RATE_LIMIT_WINDOW_MS`, `MAX_ATTACHMENT_SIZE` e `LOG_LEVEL`. Os nomes `BAILEYS_*` são legado.
- `MARK_ONLINE_ON_CONNECT` (padrão `false`): só com `TRUE` a sessão envia presença `available` ao conectar (`whatsmeow/internal/session/session.go`). Desligada, o WhatsApp não corta as notificações push no iPhone do dono.

## Estrutura
- `whatsmeow/`: serviço Go (`cmd/server` e `internal/*`, com `config`, `session`, `server` e `handlers`), único motor desde 11/12/2026.
- `scripts/`: `build.sh` (build e testes) e `contract-p0.mjs` (contrato HTTP).
- `ecosystem.config.cjs`: processo PM2 de produção.
- `docs/tecnicos/`: `whatsmeow.md` (módulos e histórico), `whatsmeow-contrato.md`, `deploy-producao.md`, `seguranca.md` e `sessions.md`. Logs semanais em `docs/AAAA/MM/semana-NN/`.
- `swagger.json`: referência legada.

## O que não funciona hoje
- Presença ao conectar: desde 24/12/2026 a sessão não envia mais `available` por padrão. Falta validar em produção, com iPhone pareado, se as mensagens novas continuam chegando ao CRM e se o push segue no iPhone. No Baileys, conectar sem presença fez o WhatsApp parar de empurrar mensagens ao vivo. Se acontecer, defina `MARK_ONLINE_ON_CONNECT=TRUE` no `.env` e reinicie o processo (evidência: `docs/2026/12/semana-52/24122026_fix_push_iphone_presenca_whatsmeow.md` e `docs/tecnicos/whatsmeow.md:182`).

<!-- arquivista:fim -->
