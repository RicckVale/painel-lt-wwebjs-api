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
- Requer Go 1.26+. Copie `.env.example` para `.env` (`API_KEY`, `BASE_WEBHOOK_URL`), rode `scripts/build.sh` e execute `./whatsmeow/bin/wwebjs-whatsmeow`.

## Como testar e fazer build
- `scripts/build.sh --test` (`gofmt`, `go vet`, `go test` e build)
- `node scripts/contract-p0.mjs` (teste de contrato das 61 rotas P0)

## Deploy e infra
- Produção: Server 2, pasta `/root/painel-lt-wwebjs-api`, processo PM2 `crm-wwebjs-api` na porta 7118 (`https://crmwwebjs.opsyn.com.br`).
- Atualiza com `git pull && scripts/build.sh && pm2 restart crm-wwebjs-api`. A pasta `sessions/` guarda o estado de produção.

## Estrutura
- `whatsmeow/` — serviço Go (`cmd/server` e `internal/*`), único motor ativo desde 11/12/2026.
- `scripts/` — build e testes de contrato.
- `docs/tecnicos/` — contrato e guia de deploy.

## O que não funciona hoje
- Nenhuma pendência registrada nos arquivos conferidos nesta passada.

<!-- arquivista:fim -->
