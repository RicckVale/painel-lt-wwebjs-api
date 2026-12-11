# Fix: app state com "mismatching LTHash" logo após o pareamento (whatsmeow)

## Problema
Em produção, 30 s depois de parear um iPhone (sessão `f28787ad...`), o sync inicial do app state falhou:

```
Failed to do initial fetch of app state regular_high: failed to decode app state regular_high patches:
failed to verify snapshot: failed to verify patch v194 with key 00000000A516: mismatching LTHash
```

Sem esse sync, a coleção `regular_high` fica sem estado local (arquivados, fixados, silenciados e outras
configurações de chat não chegam).

## Causa
- O erro sai de `appstate.decodeSnapshot` no whatsmeow: no full sync, o snapshot que o servidor mandou
  (v194) não bate com o próprio MAC. A conta usa só os registros do servidor e a chave de app state, então
  **repetir o full sync baixa o mesmo snapshot e falha igual**. É estado corrompido do lado do WhatsApp,
  não corrida nossa.
- O whatsmeow já estava no `main` mais recente (`v0.0.0-20261209130540-c9d56b97bb4c`): atualizar não muda nada.
  Para patches incrementais ele já ignora LTHash divergente quando o MAC do patch é válido, mas para o
  snapshot não há tolerância. Ele só emite `events.AppStateSyncError` e deixa o reparo para quem usa a lib.
- O WhatsApp Web resolve isso pedindo a coleção ao celular (`COMPANION_SYNCD_SNAPSHOT_FATAL_RECOVERY`).
  O whatsmeow tem o pedido (`BuildAppStateRecoveryRequest`) e já aplica a resposta sozinho, mas ninguém pedia.
- Não eram a causa:
  - o webhook lento em `localhost:7119`, porque o `Dispatcher` já é assíncrono (fila + workers);
  - o `Node handling took 17.5s`, que veio depois do erro e não entra na conta do LTHash;
  - os `2 duplicate contacts found in PutAllContactNames`, um aviso do sqlstore sobre outra coleção
    (`critical_unblock_low`).

## O que mudou
- **`whatsmeow/internal/session/appstate.go`** (novo): trata `AppStateSyncError` quando o erro é de corrupção
  (`ErrMismatchingLTHash` ou `ErrMismatchingPatchMAC`). Rede, chave ausente e 429 continuam com o whatsmeow.
  - Erro em patch incremental: um full sync (`FetchAppState(name, true, false)`).
  - Erro no snapshot do full sync (o caso de produção), ou full sync já tentado: pede a coleção ao celular
    (`SendPeerMessage(BuildAppStateRecoveryRequest(name))`). A resposta vira `AppStateSyncComplete` com
    `Recovery=true`, que fica no log como `App state recuperado pelo celular`.
  - Cada ação vale uma vez por coleção a cada 30 min, para não entrar em laço com o servidor nem
    incomodar o celular.
  - Um minuto depois de cada conexão, a sessão confere as coleções sem versão local
    (`FetchAppState(name, false, true)`). Coleção já sincronizada não gera tráfego. Uma coleção que ficou
    quebrada numa conexão anterior volta a ser buscada, e a corrupção cai no pedido ao celular.
  - Tudo roda em goroutine: o evento é emitido com o lock do app state preso, e chamar `FetchAppState`
    dentro do handler travaria.
- **`whatsmeow/internal/session/session.go`**: `handleEvent` encaminha `AppStateSyncError` e `AppStateSyncComplete`.
- **`whatsmeow/internal/session/appstate_test.go`** (novo): escolha da ação (com o erro de produção), limite
  por coleção, intervalo e erros que não são corrupção.

## API e banco
Sem mudança de rotas, webhooks, variáveis de ambiente ou schema. As tabelas de app state no
`sessions/whatsmeow.db` são do próprio whatsmeow: o reparo grava nelas pela API da lib.

## Como conferir
- `cd whatsmeow && go test -count=1 ./internal/session/ -run AppStateRepair`
- Em produção, depois do rebuild e do restart, um novo erro de LTHash deve vir seguido de
  `App state inconsistente ... action=recovery` e `Recuperação do app state pedida ao celular`. Quando
  o celular responder, aparece `App state recuperado pelo celular`.

## Para valer em produção
Rebuild do binário (`scripts/build.sh --test`) e `pm2 restart crm-wwebjs-api`. A sessão já pareada não
precisa de QR novo. Um minuto depois de reconectar, a sessão vê que
`regular_high` está sem versão local e faz o full sync. Se ele falhar de novo, pede a coleção ao celular.

## Pendências
- Não foi testado com celular de verdade, e não sabemos se o iPhone responde ao pedido de recuperação.
  Se não responder, o efeito fica limitado a `regular_high` (configurações de chat), sem afetar mensagens.
