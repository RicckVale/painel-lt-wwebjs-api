package events

import (
	"strconv"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/jid"
)

// MessageSerializer transforma os eventos de mensagem do whatsmeow no JSON do whatsapp-web.js que o CRM lê.
//
// O serviço sobe com o BasicSerializer (texto e metadados de mídia). A fatia de mensagens troca pelo
// serializador completo (port de src/baileys/serialize.js) chamando session.Manager.SetSerializer.
type MessageSerializer interface {
	// Message devolve a mensagem serializada; ok=false quando o evento não deve virar webhook `message`.
	Message(me types.JID, evt *waEvents.Message) (msg any, ok bool)
	// AckTarget devolve a mensagem (nossa) a que o recibo se refere, já com o ack novo.
	AckTarget(me types.JID, receipt *waEvents.Receipt, id types.MessageID, ack int) any
}

// MessageID é o id serializado do whatsapp-web.js.
type MessageID struct {
	FromMe      bool     `json:"fromMe"`
	Remote      string   `json:"remote"`
	ID          string   `json:"id"`
	Serialized  string   `json:"_serialized"`
	Participant *jid.WID `json:"participant,omitempty"`
}

// SerializeMessageID monta `<fromMe>_<remote>_<id>[_<participant>]`, igual ao serializeMessageId do Node.
func SerializeMessageID(fromMe bool, remote, id, participant string) string {
	base := strconv.FormatBool(fromMe) + "_" + remote + "_" + id
	if participant != "" {
		return base + "_" + participant
	}
	return base
}

type basicMessageData struct {
	ID         MessageID `json:"id"`
	Body       string    `json:"body"`
	Type       string    `json:"type"`
	T          int64     `json:"t"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	Author     string    `json:"author,omitempty"`
	NotifyName string    `json:"notifyName,omitempty"`
	Ack        int       `json:"ack"`
	IsNewMsg   bool      `json:"isNewMsg"`
	Star       bool      `json:"star"`
	Broadcast  bool      `json:"broadcast"`
	FromMe     bool      `json:"fromMe"`
	LID        string    `json:"lid,omitempty"`
	Mimetype   string    `json:"mimetype,omitempty"`
	Size       uint64    `json:"size,omitempty"`
	Filename   string    `json:"filename,omitempty"`
	Caption    string    `json:"caption,omitempty"`
}

// BasicMessage cobre os campos do exemplo 2.3 do contrato.
type BasicMessage struct {
	Data         basicMessageData `json:"_data"`
	ID           MessageID        `json:"id"`
	Ack          int              `json:"ack"`
	HasMedia     bool             `json:"hasMedia"`
	Body         string           `json:"body"`
	Type         string           `json:"type"`
	Timestamp    int64            `json:"timestamp"`
	From         string           `json:"from"`
	To           string           `json:"to"`
	Author       string           `json:"author,omitempty"`
	FromMe       bool             `json:"fromMe"`
	HasQuotedMsg bool             `json:"hasQuotedMsg"`
	IsForwarded  bool             `json:"isForwarded"`
	IsStatus     bool             `json:"isStatus"`
	MentionedIDs []string         `json:"mentionedIds"`
	VCards       []string         `json:"vCards"`
	Links        []any            `json:"links"`
}

type ackMessageData struct {
	ID     MessageID `json:"id"`
	Ack    int       `json:"ack"`
	FromMe bool      `json:"fromMe"`
}

// AckMessage é a mensagem mínima de `message_ack` quando só se conhece o id.
type AckMessage struct {
	Data      ackMessageData `json:"_data"`
	ID        MessageID      `json:"id"`
	Ack       int            `json:"ack"`
	Timestamp int64          `json:"timestamp"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	FromMe    bool           `json:"fromMe"`
}

// BasicSerializer é o serializador inicial: texto e metadados de mídia. Não publica reação, edição,
// revogação, enquete nem status; esses casos entram com o serializador completo.
type BasicSerializer struct{}

// Message implementa MessageSerializer.
func (BasicSerializer) Message(me types.JID, evt *waEvents.Message) (any, bool) {
	if evt == nil || evt.Message == nil || evt.Info.ID == "" {
		return nil, false
	}
	info := evt.Info
	if info.Chat.Server == types.BroadcastServer || info.Chat.Server == types.NewsletterServer {
		return nil, false
	}
	// Edição e revogação viram message_edit / message_revoke_everyone na fatia de mensagens.
	if info.Edit != types.EditAttributeEmpty || evt.IsEdit {
		return nil, false
	}
	content := describeContent(evt.Message)
	if content.kind == "" {
		return nil, false
	}

	fromMe := info.IsFromMe
	isGroup := info.Chat.Server == types.GroupServer
	meID := jid.ToWWebJS(me.ToNonAD())

	var remoteJID types.JID
	if isGroup {
		remoteJID = info.Chat
	} else {
		alt := info.SenderAlt
		if fromMe {
			alt = info.RecipientAlt
		}
		remoteJID = jid.Canonical(info.Chat.ToNonAD(), alt.ToNonAD())
	}
	remote := jid.ToWWebJS(remoteJID)

	var participantJID types.JID
	if isGroup {
		participantJID = jid.Canonical(info.Sender.ToNonAD(), info.SenderAlt.ToNonAD())
	}
	participant := jid.ToWWebJS(participantJID)

	id := MessageID{FromMe: fromMe, Remote: remote, ID: string(info.ID)}
	if isGroup && !fromMe {
		id.Serialized = SerializeMessageID(fromMe, remote, id.ID, participant)
	} else {
		id.Serialized = SerializeMessageID(fromMe, remote, id.ID, "")
	}
	if isGroup && participant != "" {
		id.Participant = jid.ToWID(participantJID)
	}

	from, to := remote, meID
	if to == "" {
		to = remote
	}
	if fromMe {
		from, to = meID, remote
	}
	author := ""
	if isGroup {
		author = participant
		if fromMe {
			author = meID
		}
	}
	ack := AckPending
	if fromMe {
		ack = AckServer
	}
	ts := info.Timestamp.Unix()

	data := basicMessageData{
		ID: id, Body: content.body, Type: content.kind, T: ts, From: from, To: to, Author: author,
		NotifyName: info.PushName, Ack: ack, IsNewMsg: true, FromMe: fromMe,
		Mimetype: content.mimetype, Size: content.size, Filename: content.filename, Caption: content.caption,
	}
	if !isGroup && jid.IsLID(info.Chat) {
		data.LID = jid.ToWWebJS(info.Chat.ToNonAD())
	}

	mentioned := []string{}
	for _, raw := range content.contextInfo.GetMentionedJID() {
		if parsed, err := types.ParseJID(raw); err == nil {
			mentioned = append(mentioned, jid.ToWWebJS(parsed.ToNonAD()))
		}
	}

	return BasicMessage{
		Data: data, ID: id, Ack: ack, HasMedia: content.hasMedia, Body: content.body, Type: content.kind,
		Timestamp: ts, From: from, To: to, Author: author, FromMe: fromMe,
		HasQuotedMsg: content.contextInfo.GetQuotedMessage() != nil,
		IsForwarded:  content.contextInfo.GetIsForwarded(),
		MentionedIDs: mentioned, VCards: []string{}, Links: []any{},
	}, true
}

// AckTarget implementa MessageSerializer.
func (BasicSerializer) AckTarget(me types.JID, receipt *waEvents.Receipt, id types.MessageID, ack int) any {
	meID := jid.ToWWebJS(me.ToNonAD())
	remote := jid.ToWWebJS(jid.Canonical(receipt.Chat.ToNonAD(), receipt.SenderAlt.ToNonAD()))
	msgID := MessageID{FromMe: true, Remote: remote, ID: string(id), Serialized: SerializeMessageID(true, remote, string(id), "")}
	return AckMessage{
		Data: ackMessageData{ID: msgID, Ack: ack, FromMe: true},
		ID:   msgID, Ack: ack, Timestamp: receipt.Timestamp.Unix(), From: meID, To: remote, FromMe: true,
	}
}

// AckFromReceipt converte o tipo de recibo do whatsmeow na escala do whatsapp-web.js.
// ok=false para recibos que não mudam o ack de uma mensagem nossa (retry, read-self, sender…).
func AckFromReceipt(t types.ReceiptType) (ack int, ok bool) {
	switch t {
	case types.ReceiptTypeDelivered:
		return AckDevice, true
	case types.ReceiptTypeRead:
		return AckRead, true
	case types.ReceiptTypePlayed:
		return AckPlayed, true
	case types.ReceiptTypeServerError:
		return AckError, true
	default:
		return 0, false
	}
}

type contentInfo struct {
	kind        string
	body        string
	hasMedia    bool
	mimetype    string
	size        uint64
	filename    string
	caption     string
	contextInfo *waE2E.ContextInfo
}

// describeContent segue o messageType/messageBody de src/baileys/serialize.js para os tipos básicos.
func describeContent(m *waE2E.Message) contentInfo {
	switch {
	case m.GetConversation() != "":
		return contentInfo{kind: "chat", body: m.GetConversation()}
	case m.GetExtendedTextMessage() != nil:
		ext := m.GetExtendedTextMessage()
		return contentInfo{kind: "chat", body: ext.GetText(), contextInfo: ext.GetContextInfo()}
	case m.GetImageMessage() != nil:
		img := m.GetImageMessage()
		return contentInfo{kind: "image", body: img.GetCaption(), caption: img.GetCaption(), hasMedia: true,
			mimetype: img.GetMimetype(), size: img.GetFileLength(), contextInfo: img.GetContextInfo()}
	case m.GetVideoMessage() != nil:
		vid := m.GetVideoMessage()
		return contentInfo{kind: "video", body: vid.GetCaption(), caption: vid.GetCaption(), hasMedia: true,
			mimetype: vid.GetMimetype(), size: vid.GetFileLength(), contextInfo: vid.GetContextInfo()}
	case m.GetPtvMessage() != nil:
		ptv := m.GetPtvMessage()
		return contentInfo{kind: "video", hasMedia: true, mimetype: ptv.GetMimetype(), size: ptv.GetFileLength(),
			contextInfo: ptv.GetContextInfo()}
	case m.GetAudioMessage() != nil:
		audio := m.GetAudioMessage()
		kind := "audio"
		if audio.GetPTT() {
			kind = "ptt"
		}
		return contentInfo{kind: kind, hasMedia: true, mimetype: audio.GetMimetype(), size: audio.GetFileLength(),
			contextInfo: audio.GetContextInfo()}
	case m.GetDocumentMessage() != nil:
		doc := m.GetDocumentMessage()
		return contentInfo{kind: "document", body: doc.GetCaption(), caption: doc.GetCaption(), hasMedia: true,
			mimetype: doc.GetMimetype(), size: doc.GetFileLength(), filename: doc.GetFileName(),
			contextInfo: doc.GetContextInfo()}
	case m.GetStickerMessage() != nil:
		sticker := m.GetStickerMessage()
		return contentInfo{kind: "sticker", hasMedia: true, mimetype: sticker.GetMimetype(),
			size: sticker.GetFileLength(), contextInfo: sticker.GetContextInfo()}
	case m.GetLocationMessage() != nil:
		return contentInfo{kind: "location", contextInfo: m.GetLocationMessage().GetContextInfo()}
	case m.GetLiveLocationMessage() != nil:
		return contentInfo{kind: "location", contextInfo: m.GetLiveLocationMessage().GetContextInfo()}
	case m.GetContactMessage() != nil:
		contact := m.GetContactMessage()
		return contentInfo{kind: "vcard", body: contact.GetVcard(), contextInfo: contact.GetContextInfo()}
	case m.GetContactsArrayMessage() != nil:
		return contentInfo{kind: "multi_vcard", contextInfo: m.GetContactsArrayMessage().GetContextInfo()}
	default:
		return contentInfo{}
	}
}
