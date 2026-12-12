package messaging

import (
	"errors"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/events"
)

func TestInboundMessagePublishedOncePerID(t *testing.T) {
	h := newHarness(t, Config{})
	evt := incoming("3EB0IN1", maria, maria, text("Olá"))

	if !h.receive(evt) {
		t.Fatal("mensagem nova deveria virar webhook")
	}
	data := h.payload(events.Message, 0)
	if dig(data, "message", "id", "_serialized") != "false_5511999990000@c.us_3EB0IN1" || dig(data, "message", "body") != "Olá" ||
		dig(data, "message", "from") != mariaChat || dig(data, "message", "to") != "5511888880000@c.us" ||
		dig(data, "message", "_data", "notifyName") != "Maria" || dig(data, "message", "ack") != float64(0) {
		t.Errorf("payload = %v", data)
	}
	if rec := h.stored("3EB0IN1"); rec == nil || rec.ChatID != mariaChat {
		t.Errorf("mensagem não foi guardada: %+v", rec)
	}

	// O mesmo id de novo (reentrega, retry) não repete o webhook.
	h.reset()
	if h.receive(incoming("3EB0IN1", maria, maria, text("Olá"))) {
		t.Error("id repetido não pode virar webhook de novo")
	}
	if got := h.types(); len(got) != 0 {
		t.Errorf("eventos repetidos: %v", got)
	}
}

func TestInboundAddressingAndOwnMessages(t *testing.T) {
	tests := []struct {
		name     string
		evt      func() *waEvents.Message
		dataType string
		remote   string
		author   any
		lid      any
	}{
		{"LID com telefone alternativo vira @c.us", func() *waEvents.Message {
			evt := incoming("L1", mariaLID, mariaLID, text("oi"))
			evt.Info.SenderAlt = maria
			return evt
		}, events.Message, mariaChat, nil, "123456789012345@lid"},
		{"grupo traz author", func() *waEvents.Message {
			evt := incoming("G1", group, mariaLID, text("oi grupo"))
			evt.Info.SenderAlt = maria
			return evt
		}, events.Message, groupChat, mariaChat, nil},
		{"enviada pelo celular vira message_create", func() *waEvents.Message {
			evt := incoming("P1", maria, meDevice, &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{Message: text("do celular")}})
			evt.Message = text("do celular")
			return evt
		}, events.MessageCreate, mariaChat, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, Config{})
			if !h.receive(tt.evt()) {
				t.Fatal("deveria publicar")
			}
			data := h.payload(tt.dataType, 0)
			if dig(data, "message", "id", "remote") != tt.remote || dig(data, "message", "author") != tt.author || dig(data, "message", "_data", "lid") != tt.lid {
				t.Errorf("remote=%v author=%v lid=%v", dig(data, "message", "id", "remote"), dig(data, "message", "author"), dig(data, "message", "_data", "lid"))
			}
		})
	}
}

func TestInboundSkipsWhatIsNotAChatMessage(t *testing.T) {
	status := types.NewJID("status", types.BroadcastServer)
	channel := types.NewJID("120363111", types.NewsletterServer)
	tests := []struct {
		name string
		evt  *waEvents.Message
	}{
		{"status", incoming("S1", status, maria, text("story"))},
		{"canal", incoming("N1", channel, channel, text("post"))},
		{"sem conteúdo", incoming("E1", maria, maria, &waE2E.Message{})},
		{"só chave de grupo", incoming("K1", group, maria, &waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{}})},
		{"sem id", incoming("", maria, maria, text("oi"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, Config{})
			if h.receive(tt.evt) {
				t.Error("não deveria publicar")
			}
			if got := h.types(); len(got) != 0 {
				t.Errorf("eventos: %v", got)
			}
		})
	}
	if _, ok := newHarness(t, Config{}).svc.Message(meDevice, nil); ok {
		t.Error("evento nil")
	}
}

func TestSerializerWithoutSessionStillSerializes(t *testing.T) {
	h := newHarness(t, Config{})
	other := types.NewADJID("5511000000000", 0, 1)
	msg, ok := h.svc.Message(other, incoming("X1", maria, maria, text("oi")))
	if !ok || msg == nil {
		t.Fatal("sem sessão, a mensagem ainda precisa ser serializada")
	}
	if _, ok := h.svc.Message(other, incoming("X2", maria, maria, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{}})); ok {
		t.Error("reação nunca vira `message`")
	}
	if h.stored("X1") != nil {
		t.Error("sem sessão não há onde guardar")
	}
}

func reactionEvent(id string, chat, sender types.JID, targetID string, keyFromMe bool, emoji string) *waEvents.Message {
	return incoming(id, chat, sender, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key: &waCommon.MessageKey{ID: proto.String(targetID), FromMe: proto.Bool(keyFromMe)}, Text: proto.String(emoji), SenderTimestampMS: proto.Int64(1765450100000)}})
}

func TestReactionWebhook(t *testing.T) {
	h := newHarness(t, Config{})
	sent, err := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"minha mensagem"`)})
	if err != nil {
		t.Fatal(err)
	}
	h.reset()

	// A chave vem do ponto de vista de quem reagiu (fromMe=false): o alvo é nosso porque está guardado como nosso.
	if h.receive(reactionEvent("R1", maria, maria, sent.ID.ID, false, "👍")) {
		t.Error("reação não vira `message`")
	}
	if got := h.types(); !equalStrings(got, []string{events.MessageReaction}) {
		t.Fatalf("eventos = %v", got)
	}
	reaction := h.payload(events.MessageReaction, 0)["reaction"]
	if dig(reaction, "reaction") != "👍" || dig(reaction, "msgId", "id") != sent.ID.ID || dig(reaction, "msgId", "fromMe") != true ||
		dig(reaction, "msgId", "_serialized") != "true_5511999990000@c.us_"+sent.ID.ID || dig(reaction, "senderId") != mariaChat ||
		dig(reaction, "fromMe") != false || dig(reaction, "id", "_serialized") != "false_5511999990000@c.us_R1" ||
		dig(reaction, "timestamp") != float64(1765450100) || dig(reaction, "ack") != float64(1) || dig(reaction, "orphan") != float64(0) || dig(reaction, "read") != false {
		t.Errorf("reaction = %v", reaction)
	}
	if h.stored("R1") != nil {
		t.Error("reação não é guardada como mensagem")
	}

	// Remover a reação chega com texto vazio.
	h.reset()
	h.receive(reactionEvent("R2", maria, maria, sent.ID.ID, false, ""))
	if got := h.payload(events.MessageReaction, 0)["reaction"]; dig(got, "reaction") != "" {
		t.Errorf("remoção = %v", got)
	}

	// Alvo desconhecido: vale a normalização da chave. Sem id de alvo, nada sai.
	h.reset()
	h.receive(reactionEvent("R3", maria, maria, "DESCONHECIDA", true, "❤️"))
	if got := h.payload(events.MessageReaction, 0)["reaction"]; dig(got, "msgId", "fromMe") != false {
		t.Errorf("alvo desconhecido = %v", got)
	}
	h.reset()
	h.receive(reactionEvent("R4", maria, maria, "", false, "👍"))
	if got := h.types(); len(got) != 0 {
		t.Errorf("reação sem alvo publicou %v", got)
	}
}

func protocolEvent(id string, chat, sender types.JID, kind waE2E.ProtocolMessage_Type, targetID string, edited *waE2E.Message) *waEvents.Message {
	return incoming(id, chat, sender, &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: kind.Enum(), Key: &waCommon.MessageKey{ID: proto.String(targetID), FromMe: proto.Bool(true)}, EditedMessage: edited}})
}

func TestRevokeWebhook(t *testing.T) {
	h := newHarness(t, Config{})
	h.receive(incoming("IN1", maria, maria, text("vou apagar")))
	h.reset()

	if h.receive(protocolEvent("REV1", maria, maria, waE2E.ProtocolMessage_REVOKE, "IN1", nil)) {
		t.Error("revogação não vira `message`")
	}
	if got := h.types(); !equalStrings(got, []string{events.MessageRevokeEveryone}) {
		t.Fatalf("eventos = %v", got)
	}
	data := h.payload(events.MessageRevokeEveryone, 0)
	// O ingest do CRM lê message._data.protocolMessageKey.id.
	if dig(data, "message", "type") != "revoked" || dig(data, "message", "_data", "type") != "revoked" ||
		dig(data, "message", "_data", "protocolMessageKey", "id") != "IN1" || dig(data, "message", "protocolMessageKey", "remote") != mariaChat ||
		dig(data, "message", "_data", "protocolMessageKey", "fromMe") != false {
		t.Errorf("message = %v", data["message"])
	}
	if dig(data, "revokedMsg", "body") != "vou apagar" || dig(data, "revokedMsg", "id", "id") != "IN1" {
		t.Errorf("revokedMsg = %v", data["revokedMsg"])
	}
	if rec := h.stored("IN1"); rec == nil || !rec.Revoked || rec.Source.Message != nil {
		t.Errorf("armazenamento depois de revogar: %+v", rec)
	}

	// Mensagem que o serviço nunca viu: sai o evento com a chave, sem revokedMsg.
	h.reset()
	h.receive(protocolEvent("REV2", maria, maria, waE2E.ProtocolMessage_REVOKE, "NUNCA-VISTA", nil))
	data = h.payload(events.MessageRevokeEveryone, 0)
	if dig(data, "message", "_data", "protocolMessageKey", "id") != "NUNCA-VISTA" || data["revokedMsg"] != nil {
		t.Errorf("revogação de desconhecida = %v", data)
	}

	// Outros tipos de mensagem de protocolo (chaves de app-state, histórico) não geram evento.
	h.reset()
	h.receive(protocolEvent("PROTO1", maria, maria, waE2E.ProtocolMessage_APP_STATE_SYNC_KEY_SHARE, "X", nil))
	h.receive(protocolEvent("PROTO2", maria, maria, waE2E.ProtocolMessage_REVOKE, "", nil))
	if got := h.types(); len(got) != 0 {
		t.Errorf("eventos = %v", got)
	}
}

func TestEditWebhook(t *testing.T) {
	h := newHarness(t, Config{})
	h.receive(incoming("IN1", maria, maria, text("texto antigo")))
	h.reset()

	edit := protocolEvent("ED1", maria, maria, waE2E.ProtocolMessage_MESSAGE_EDIT, "IN1", text("texto novo"))
	// O whatsmeow entrega a edição dentro de um envelope editedMessage.
	edit.RawMessage = &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{Message: edit.Message}}
	edit.IsEdit = true
	if h.receive(edit) {
		t.Error("edição não vira `message`")
	}
	data := h.payload(events.MessageEdit, 0)
	if data["newBody"] != "texto novo" || data["prevBody"] != "texto antigo" || dig(data, "message", "id", "id") != "IN1" || dig(data, "message", "body") != "texto novo" {
		t.Errorf("message_edit = %v", data)
	}
	if rec := h.stored("IN1"); rec.Source.Message.GetConversation() != "texto novo" {
		t.Errorf("conteúdo guardado = %v", rec.Source.Message)
	}

	// Edição de mensagem que o serviço não tem: sai com o id do alvo e prevBody vazio.
	h.reset()
	h.receive(protocolEvent("ED2", maria, maria, waE2E.ProtocolMessage_MESSAGE_EDIT, "NUNCA-VISTA", text("editada")))
	data = h.payload(events.MessageEdit, 0)
	if data["newBody"] != "editada" || data["prevBody"] != "" || dig(data, "message", "id", "id") != "NUNCA-VISTA" {
		t.Errorf("edição de desconhecida = %v", data)
	}

	// Quem não é o autor não edita: mensagem nossa "editada" por terceiro é ignorada.
	sent, _ := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"minha"`)})
	h.reset()
	h.receive(protocolEvent("ED3", maria, maria, waE2E.ProtocolMessage_MESSAGE_EDIT, sent.ID.ID, text("adulterada")))
	if got := h.types(); len(got) != 0 {
		t.Errorf("edição de terceiro publicou %v", got)
	}
	if rec := h.stored(sent.ID.ID); rec.Source.Message.GetConversation() != "minha" {
		t.Error("mensagem nossa foi alterada por terceiro")
	}

	// Edição sem conteúdo novo não gera evento.
	h.reset()
	h.receive(protocolEvent("ED4", maria, maria, waE2E.ProtocolMessage_MESSAGE_EDIT, "IN1", nil))
	if got := h.types(); len(got) != 0 {
		t.Errorf("edição vazia publicou %v", got)
	}
}

func TestMediaWebhook(t *testing.T) {
	tests := []struct {
		name      string
		cfg       Config
		evt       *waEvents.Message
		setup     func(h *harness)
		wantMedia bool
		downloads int
	}{
		{"imagem recebida dentro do limite", Config{}, incoming("M1", maria, maria, image(500)), nil, true, 1},
		{"no limite exato fica de fora (size < max)", Config{}, incoming("M2", maria, maria, image(1000)), nil, false, 0},
		{"callback media desligado", Config{MediaEnabled: func() bool { return false }}, incoming("M3", maria, maria, image(500)), nil, false, 0},
		{"enviada por nós pelo celular não baixa", Config{}, incoming("M4", maria, meDevice, image(500)), nil, false, 0},
		{"texto não tem mídia", Config{}, incoming("M5", maria, maria, text("oi")), nil, false, 0},
		{"falha no download não publica", Config{}, incoming("M6", maria, maria, image(500)), func(h *harness) { h.client.downloadErr = errors.New("410") }, false, 1},
		{"arquivo real maior que o declarado é descartado", Config{}, incoming("M7", maria, maria, image(500)), func(h *harness) { h.client.download = make([]byte, 2000) }, false, 1},
		{"id repetido não baixa de novo", Config{}, incoming("M8", maria, maria, image(500)), func(h *harness) {
			h.receive(incoming("M8", maria, maria, image(500)))
			h.client.downloads = 0
			h.reset()
		}, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, tt.cfg)
			if tt.setup != nil {
				tt.setup(h)
			}
			h.receive(tt.evt)
			hasMedia := false
			for _, dataType := range h.types() {
				hasMedia = hasMedia || dataType == events.Media
			}
			if hasMedia != tt.wantMedia || h.client.downloads != tt.downloads {
				t.Fatalf("media=%v downloads=%d, quero media=%v downloads=%d (eventos %v)", hasMedia, h.client.downloads, tt.wantMedia, tt.downloads, h.types())
			}
			if !tt.wantMedia {
				return
			}
			// `media` sai depois do `message` e leva a mesma mensagem.
			if got := h.types(); !equalStrings(got, []string{events.Message, events.Media}) {
				t.Errorf("ordem = %v", got)
			}
			data := h.payload(events.Media, 0)
			if dig(data, "messageMedia", "mimetype") != "image/jpeg" || dig(data, "messageMedia", "data") != "Ynl0ZXMtZGEtbWlkaWE=" ||
				dig(data, "messageMedia", "filename") != "M1.jpg" || dig(data, "message", "id", "id") != "M1" || dig(data, "message", "hasMedia") != true {
				t.Errorf("media = %v", data)
			}
		})
	}
}

func TestAckTarget(t *testing.T) {
	h := newHarness(t, Config{})
	sent, err := h.svc.Send(t.Context(), sessionID, SendRequest{ChatID: mariaChat, ContentType: ContentString, Content: []byte(`"oi"`)})
	if err != nil {
		t.Fatal(err)
	}
	h.reset()
	receipt := &waEvents.Receipt{MessageSource: types.MessageSource{Chat: maria, Sender: maria}, Timestamp: now}
	id := types.MessageID(sent.ID.ID)

	steps := []struct {
		name          string
		ack           int
		wantPayload   float64
		wantStoredAck int
	}{
		{"entregue", events.AckDevice, 2, 2},
		{"lido", events.AckRead, 3, 3},
		{"entregue atrasado não rebaixa o que está guardado", events.AckDevice, 2, 3},
		{"reproduzido", events.AckPlayed, 4, 4},
		{"erro", events.AckError, -1, -1},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			h.sess.Publish(events.MessageAck, events.MessageAckData{Message: h.svc.AckTarget(meDevice, receipt, id, step.ack), Ack: step.ack})
			data := h.payload(events.MessageAck, 0)
			h.reset()
			if dig(data, "message", "ack") != step.wantPayload || dig(data, "ack") != step.wantPayload || dig(data, "message", "body") != "oi" ||
				dig(data, "message", "id", "_serialized") != sent.ID.Serialized || dig(data, "message", "fromMe") != true {
				t.Errorf("message_ack = %v", data)
			}
			if rec := h.stored(sent.ID.ID); rec.Ack != step.wantStoredAck {
				t.Errorf("ack guardado = %d, quero %d", rec.Ack, step.wantStoredAck)
			}
		})
	}

	// Mensagem que o serviço não guardou (enviada antes de ele existir): payload mínimo, pelo recibo.
	h.sess.Publish(events.MessageAck, events.MessageAckData{Message: h.svc.AckTarget(meDevice, receipt, "ANTIGA", events.AckRead), Ack: events.AckRead})
	data := h.payload(events.MessageAck, 0)
	if dig(data, "message", "id", "_serialized") != "true_5511999990000@c.us_ANTIGA" || dig(data, "message", "ack") != float64(3) {
		t.Errorf("ack de desconhecida = %v", data)
	}
	// Conta sem sessão em memória: também cai no payload mínimo.
	if h.svc.AckTarget(types.NewADJID("5511000000000", 0, 1), receipt, id, events.AckRead) == nil {
		t.Error("ack sem sessão devolveu nil")
	}
}

func webMessage(id string, fromMe bool, ts time.Time, message *waE2E.Message) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:     &waCommon.MessageKey{ID: proto.String(id), FromMe: proto.Bool(fromMe)},
		Message: message, MessageTimestamp: proto.Uint64(uint64(ts.Unix())), PushName: proto.String("Maria"),
	}}
}

func historySync(kind waHistorySync.HistorySync_HistorySyncType, messages ...*waHistorySync.HistorySyncMsg) *waHistorySync.HistorySync {
	return &waHistorySync.HistorySync{SyncType: kind.Enum(), Progress: proto.Uint32(100), Conversations: []*waHistorySync.Conversation{
		{ID: proto.String(maria.String()), Messages: messages},
	}}
}

// A regra gravada do projeto: histórico só vira webhook para id novo e dentro da idade máxima.
func TestHistoryWebhookRule(t *testing.T) {
	fresh, old := now.Add(-10*time.Minute), now.Add(-16*time.Minute)
	tests := []struct {
		name     string
		maxAge   int
		ts       time.Time
		fromMe   bool
		known    bool
		wantType string // "" = nenhum webhook de mensagem
	}{
		{"nova e recente: vira message", 900, fresh, false, false, events.Message},
		{"nova e recente, nossa: vira message_create", 900, fresh, true, false, events.MessageCreate},
		{"no limite exato da janela ainda entra", 900, now.Add(-900 * time.Second), false, false, events.Message},
		{"um segundo além da janela fica de fora", 900, now.Add(-901 * time.Second), false, false, ""},
		{"nova mas antiga: só armazenamento", 900, old, false, false, ""},
		{"recente mas id já visto: não repete", 900, fresh, false, true, ""},
		{"janela 0: histórico nunca vira webhook", -99, fresh, false, false, ""},
		{"janela -1: sem limite de idade", -1, now.Add(-365 * 24 * time.Hour), false, false, events.Message},
		{"janela -1 ainda exige id novo", -1, old, false, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, Config{HistoryWebhookMaxAgeSeconds: tt.maxAge})
			if tt.maxAge == -99 {
				h.svc.cfg.HistoryWebhookMaxAgeSeconds = 0
			}
			if tt.known {
				h.receive(incoming("H1", maria, maria, text("já vista")))
				h.reset()
			}
			h.svc.ProcessHistory(h.sess, historySync(waHistorySync.HistorySync_RECENT, webMessage("H1", tt.fromMe, tt.ts, text("do histórico"))))

			var messageEvents []string
			for _, dataType := range h.types() {
				if dataType != events.HistoryReady {
					messageEvents = append(messageEvents, dataType)
				}
			}
			if tt.wantType == "" {
				if len(messageEvents) != 0 {
					t.Errorf("não deveria publicar mensagem; publicou %v", messageEvents)
				}
			} else if !equalStrings(messageEvents, []string{tt.wantType}) {
				t.Errorf("eventos = %v, quero [%s]", messageEvents, tt.wantType)
			}
			// Com ou sem webhook, a mensagem fica disponível para o fetchMessages.
			list, err := h.svc.List(t.Context(), sessionID, mariaChat, 0, 0)
			if err != nil || len(list) != 1 || list[0].ID.ID != "H1" {
				t.Errorf("List = %v err=%v", list, err)
			}
		})
	}
}

func TestHistoryStoresAckSkipsNoiseAndCountsReady(t *testing.T) {
	h := newHarness(t, Config{})
	read := webMessage("OUT1", true, now.Add(-time.Hour), text("enviada e lida"))
	read.Message.Status = waWeb.WebMessageInfo_READ.Enum()
	sync := historySync(waHistorySync.HistorySync_INITIAL_BOOTSTRAP,
		read,
		webMessage("IN1", false, now.Add(-2*time.Hour), text("antiga")),
		webMessage("REACT", false, now, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: &waCommon.MessageKey{ID: proto.String("OUT1")}}}),
		webMessage("VAZIA", false, now, &waE2E.Message{}),
		webMessage("INVALIDA", false, now, text("o parse falha")),
		&waHistorySync.HistorySyncMsg{},
	)
	sync.Conversations = append(sync.Conversations,
		&waHistorySync.Conversation{ID: proto.String("status@broadcast"), Messages: []*waHistorySync.HistorySyncMsg{webMessage("ST1", false, now, text("story"))}},
		&waHistorySync.Conversation{ID: proto.String("jid inválido @@"), Messages: []*waHistorySync.HistorySyncMsg{webMessage("BAD", false, now, text("x"))}},
	)
	h.svc.ProcessHistory(h.sess, sync)

	if got := h.types(); !equalStrings(got, []string{events.HistoryReady}) {
		t.Fatalf("eventos = %v", got)
	}
	// chats e messages são contagens (conversa válida: 1; mensagens do lote: 5), nunca listas.
	ready := h.payload(events.HistoryReady, 0)
	if ready["syncType"] != "INITIAL_BOOTSTRAP" || ready["isLatest"] != true || ready["chats"] != float64(1) || ready["messages"] != float64(5) {
		t.Errorf("history_ready = %v", ready)
	}
	if rec := h.stored("OUT1"); rec == nil || rec.Ack != events.AckRead || !rec.Source.FromMe {
		t.Errorf("OUT1 = %+v", rec)
	}
	for _, id := range []string{"REACT", "VAZIA", "INVALIDA", "ST1", "BAD"} {
		if h.stored(id) != nil {
			t.Errorf("%s não deveria ser guardada", id)
		}
	}

	// Sob demanda guarda, mas não dispara history_ready; tipos sem mensagem são ignorados.
	h.reset()
	h.svc.ProcessHistory(h.sess, historySync(waHistorySync.HistorySync_ON_DEMAND, webMessage("OD1", false, now.Add(-time.Hour), text("sob demanda"))))
	h.svc.ProcessHistory(h.sess, historySync(waHistorySync.HistorySync_PUSH_NAME, webMessage("PN1", false, now, text("x"))))
	h.svc.ProcessHistory(h.sess, nil)
	if got := h.types(); len(got) != 0 {
		t.Errorf("eventos = %v", got)
	}
	if h.stored("OD1") == nil || h.stored("PN1") != nil {
		t.Error("armazenamento do histórico sob demanda / push name")
	}
}

func TestHistoryReadyDebouncesBatches(t *testing.T) {
	h := newHarness(t, Config{HistoryReadyDebounce: 40 * time.Millisecond})
	first := historySync(waHistorySync.HistorySync_RECENT, webMessage("A1", false, now.Add(-time.Hour), text("a")))
	first.Progress = proto.Uint32(50)
	h.svc.ProcessHistory(h.sess, first)
	h.svc.ProcessHistory(h.sess, historySync(waHistorySync.HistorySync_RECENT, webMessage("A2", false, now.Add(-time.Hour), text("b")), webMessage("A3", false, now.Add(-time.Hour), text("c"))))
	if got := h.types(); len(got) != 0 {
		t.Fatalf("history_ready saiu antes do silêncio: %v", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(h.types()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := h.types(); !equalStrings(got, []string{events.HistoryReady}) {
		t.Fatalf("eventos = %v", got)
	}
	ready := h.payload(events.HistoryReady, 0)
	if ready["chats"] != float64(2) || ready["messages"] != float64(3) || ready["isLatest"] != true || ready["syncType"] != "RECENT" {
		t.Errorf("history_ready = %v", ready)
	}

	// Sessão desvinculada no meio do lote: o history_ready pendente é descartado e as mensagens saem.
	h.reset()
	h.svc.ProcessHistory(h.sess, historySync(waHistorySync.HistorySync_RECENT, webMessage("B1", false, now.Add(-time.Hour), text("d"))))
	h.svc.HandleEvent(h.sess, &waEvents.LoggedOut{})
	time.Sleep(80 * time.Millisecond)
	if got := h.types(); len(got) != 0 {
		t.Errorf("eventos depois do logout: %v", got)
	}
	if h.stored("A1") != nil || h.stored("B1") != nil {
		t.Error("mensagens da sessão desvinculada deveriam ter sido apagadas")
	}
}

func TestHistorySyncEventAndAccountPurge(t *testing.T) {
	h := newHarness(t, Config{})
	h.svc.HandleEvent(h.sess, &waEvents.HistorySync{Data: historySync(waHistorySync.HistorySync_RECENT, webMessage("EV1", false, now.Add(-time.Minute), text("recente")))})
	if got := h.types(); !equalStrings(got, []string{events.Message, events.HistoryReady}) {
		t.Errorf("eventos = %v", got)
	}

	// Sessão pareada de novo com outro número: as mensagens da conta antiga saem na conexão.
	h.sess.Me = types.NewADJID("5511000000000", 0, 2)
	h.svc.HandleEvent(h.sess, &waEvents.Connected{})
	if h.stored("EV1") != nil {
		t.Error("mensagem de outra conta deveria ter sido apagada")
	}
}

func TestMediaGoneIsNotDownloadedAgain(t *testing.T) {
	h := newHarness(t, Config{})
	h.client.downloadErr = whatsmeow.ErrMediaDownloadFailedWith403
	h.receive(incoming("G1", maria, maria, image(500)))
	if h.client.downloads != 1 {
		t.Fatalf("primeira tentativa: downloads = %d", h.client.downloads)
	}
	// Download pelo HTTP da mesma mensagem e novos webhooks: o 403 já está guardado, sem ir ao servidor.
	for i := 0; i < 3; i++ {
		if _, err := h.svc.DownloadMedia(t.Context(), sessionID, mariaChat, "G1"); !errors.Is(err, ErrDownloadFailed) {
			t.Fatalf("erro = %v, quero %v", err, ErrDownloadFailed)
		}
	}
	if h.client.downloads != 1 {
		t.Fatalf("cache negativo: downloads = %d, quero 1", h.client.downloads)
	}
	// Outra mensagem não é afetada.
	h.client.downloadErr = nil
	h.receive(incoming("G2", maria, maria, image(500)))
	if h.client.downloads != 2 {
		t.Errorf("outra mensagem deveria baixar: downloads = %d", h.client.downloads)
	}
	// Erro passageiro (rede) não entra no cache.
	h.client.downloadErr = errors.New("timeout")
	h.receive(incoming("G3", maria, maria, image(500)))
	h.client.downloads = 0
	_, _ = h.svc.DownloadMedia(t.Context(), sessionID, mariaChat, "G3")
	if h.client.downloads != 1 {
		t.Errorf("erro passageiro deve tentar de novo: downloads = %d", h.client.downloads)
	}
	// Passadas 6 h, tenta de novo.
	h.svc.cfg.Now = func() time.Time { return time.Now().Add(7 * time.Hour) }
	h.client.downloads = 0
	_, _ = h.svc.DownloadMedia(t.Context(), sessionID, mariaChat, "G1")
	if h.client.downloads != 1 {
		t.Errorf("depois do TTL deveria tentar de novo: downloads = %d", h.client.downloads)
	}
}
