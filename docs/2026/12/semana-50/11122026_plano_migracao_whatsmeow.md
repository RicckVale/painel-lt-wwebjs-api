# Plano: migração do motor Baileys para whatsmeow (Go)

## Contexto
Decisão do dono: trocar o Baileys pelo [whatsmeow](https://github.com/tulir/whatsmeow) (Go) e remover o Baileys ao final. A troca mantém a API HTTP, os webhooks e o WebSocket do wwebjs, para o `api/` e o `web/` não mudarem.

## O que foi feito nesta fatia
- Contrato e mapeamento em `wwebjs/docs/tecnicos/whatsmeow-contrato.md`: 149 rotas com prioridade (61 P0 usadas pelo `api/`), eventos de webhook/WebSocket com JSON de exemplo, mapeamento de cada operação para a API do whatsmeow, lacunas e riscos, layout Go, armazenamento e variáveis de ambiente.
- Nenhum código de produção foi alterado.

## Achados que mudam o plano
- **Go não está instalado** no ambiente de trabalho (`go version` inexistente). O `go.mod` do whatsmeow exige Go 1.26.0 (toolchain 1.27.4). A fatia 2 começa instalando Go.
- Três eventos que o `api/` trata (`chat_muted`, `chat_pinned`, `chat_unarchived`) não têm emissor no wwebjs atual. Mute/pin/arquivar pelo celular não chegam ao CRM hoje. O whatsmeow permite emitir esses eventos pelo app-state (fatia 4).
- `history_ready` sempre carrega contagens (`chats` e `messages` são números), não listas.
- Whatsmeow não guarda chats nem mensagens. O armazenamento de histórico (`chats`, `messages`, `contacts`) precisa ser próprio, no mesmo SQLite do sqlstore.
- `Logout` do whatsmeow já apaga o store local; o terminate só limpa as linhas próprias depois, e só se o unlink funcionar.

## Como conferir
- Ler `wwebjs/docs/tecnicos/whatsmeow-contrato.md`, seção 1.3 (tabela de rotas) e seção 2 (eventos).
- Após instalar Go: `go version` deve mostrar 1.26 ou superior. Os itens marcados [V] na seção 3 devem ser validados com `go doc` antes de codar.

## Próximas fatias
1. Go base: sessões, QR e webhooks (pré-requisito: Go 1.26+ instalado).
2. Go mensagens e mídia.
3. Go chats, contatos, grupos e canais.
4. Cutover: remover Baileys, trocar o processo PM2 e documentar.

## Pendente
- Aviso de re-pareamento no cutover: credenciais Baileys não migram, então cada número faz QR de novo.
- Driver SQLite pure Go com `sqlstore.NewWithDB` ainda não validado.
