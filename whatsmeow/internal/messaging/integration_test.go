package messaging

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// O serializador de leitura (usado pelo chatstore no fetchMessages e no lastMessage) devolve o mesmo
// formato do webhook, lê o ack do status guardado e não grava nada: chamar o serializador do núcleo
// (Service.Message) para uma mensagem guardada a esconderia (id já visto) e vazaria a decisão em memória.
func TestStoredSerializerIsPure(t *testing.T) {
	h := newHarness(t, Config{})
	evt := incoming("ST1", maria, maria, text("guardada no chatstore"))
	status := waWeb.WebMessageInfo_READ // ack 3
	evt.SourceWebMsg = &waWeb.WebMessageInfo{Status: &status}

	ser := h.svc.StoredSerializer()
	for range 2 {
		raw, ok := ser.Message(meDevice, evt)
		if !ok {
			t.Fatal("mensagem de conteúdo deveria serializar sempre, mesmo repetida")
		}
		msg, isFull := raw.(*serialize.Message)
		if !isFull {
			t.Fatalf("quero o serializador completo, veio %T", raw)
		}
		if msg.Body != "guardada no chatstore" || msg.Ack != 3 || msg.ID.Remote != mariaChat {
			t.Errorf("mensagem = %+v", msg)
		}
	}
	if rec := h.stored("ST1"); rec != nil {
		t.Errorf("o serializador de leitura não pode gravar: %+v", rec)
	}
	n := 0
	h.svc.decisions.Range(func(any, any) bool { n++; return true })
	if n != 0 {
		t.Errorf("decisões vazadas na memória: %d", n)
	}
	// Sem status guardado, vale o ack padrão, o mesmo do webhook ao vivo.
	evt.SourceWebMsg = nil
	raw, _ := ser.Message(meDevice, evt)
	if got := raw.(*serialize.Message).Ack; got != serialize.DefaultAck(false) {
		t.Errorf("ack sem status = %d", got)
	}
	// Reação e protocolo não são mensagens de conversa.
	reaction := incoming("R1", maria, maria, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{}})
	if _, ok := ser.Message(meDevice, reaction); ok {
		t.Error("reação não deveria serializar como mensagem")
	}
}

// Envio, edição e exclusão feitos pela API não geram events.Message no whatsmeow: o motor avisa quem
// mais guarda mensagens (o chatstore) pelo hook de mensagem própria.
func TestOwnMessageHook(t *testing.T) {
	h := newHarness(t, Config{})
	type call struct {
		session string
		evt     *waEvents.Message
	}
	var calls []call
	h.svc.OnOwnMessage(func(sessionID string, evt *waEvents.Message) {
		calls = append(calls, call{sessionID, evt})
	})
	ctx := context.Background()

	sent, err := h.svc.Send(ctx, sessionID, SendRequest{ChatID: mariaChat, ContentType: "string", Content: []byte(`"olá"`)})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("envio deveria avisar uma vez; chamadas = %d", len(calls))
	}
	first := calls[0]
	if first.session != sessionID || string(first.evt.Info.ID) != sent.ID.ID || !first.evt.Info.IsFromMe ||
		first.evt.Info.Chat != maria || first.evt.Message.GetConversation() != "olá" || !first.evt.Info.Timestamp.Equal(now) {
		t.Errorf("evento do envio = %+v", first.evt.Info)
	}

	if _, err := h.svc.Edit(ctx, sessionID, mariaChat, sent.ID.ID, "olá, editado"); err != nil {
		t.Fatal(err)
	}
	edit := calls[1].evt.Message.GetProtocolMessage()
	if edit.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || edit.GetKey().GetID() != sent.ID.ID || edit.GetEditedMessage().GetConversation() != "olá, editado" {
		t.Errorf("edição = %v", calls[1].evt.Message)
	}

	// Apagar só para mim também tira a mensagem do outro armazenamento.
	if err := h.svc.Delete(ctx, sessionID, mariaChat, sent.ID.ID, false); err != nil {
		t.Fatal(err)
	}
	revoke := calls[2].evt.Message.GetProtocolMessage()
	if revoke.GetType() != waE2E.ProtocolMessage_REVOKE || revoke.GetKey().GetID() != sent.ID.ID || calls[2].evt.Info.Chat != maria {
		t.Errorf("exclusão = %v", calls[2].evt.Message)
	}

	again, err := h.svc.Send(ctx, sessionID, SendRequest{ChatID: mariaChat, ContentType: "string", Content: []byte(`"de novo"`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Delete(ctx, sessionID, mariaChat, again.ID.ID, true); err != nil {
		t.Fatal(err)
	}
	last := calls[len(calls)-1].evt.Message.GetProtocolMessage()
	if len(calls) != 5 || last.GetType() != waE2E.ProtocolMessage_REVOKE || last.GetKey().GetID() != again.ID.ID {
		t.Errorf("apagar para todos = %d chamadas, última %v", len(calls), last)
	}

	// Falha no envio não avisa.
	h.client.sendErr = context.DeadlineExceeded
	_, _ = h.svc.Send(ctx, sessionID, SendRequest{ChatID: mariaChat, ContentType: "string", Content: []byte(`"x"`)})
	if len(calls) != 5 {
		t.Errorf("envio que falhou não deveria avisar: %d chamadas", len(calls))
	}
}

// Com o history_ready a cargo do chatstore, o motor só guarda o histórico e publica as mensagens novas
// (com o webhook media), sem um segundo history_ready.
func TestHistoryReadyCanBeLeftToChatStore(t *testing.T) {
	h := newHarness(t, Config{})
	h.svc.DisableHistoryReady()
	h.svc.ProcessHistory(h.sess, historySync(waHistorySync.HistorySync_RECENT,
		webMessage("H1", false, now.Add(-time.Minute), text("nova e recente")),
		webMessage("H2", false, now.Add(-time.Hour), text("antiga"))))
	if got := h.types(); !equalStrings(got, []string{events.Message}) {
		t.Errorf("eventos = %v; quero só o message da mensagem recente", got)
	}
	if h.stored("H2") == nil {
		t.Error("a mensagem antiga continua guardada para o fetchMessages")
	}
}
