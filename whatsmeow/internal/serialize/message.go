package serialize

import (
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/jid"
)

// Resolver troca um LID pelo telefone quando o mapeamento é conhecido (LID store do whatsmeow).
type Resolver interface {
	PNForLID(lid types.JID) (types.JID, bool)
}

// Context é o que o serializador precisa saber da sessão.
type Context struct {
	// Me é o telefone da conta; MeLID é o LID da mesma conta (pode ser vazio).
	Me       types.JID
	MeLID    types.JID
	Resolver Resolver
}

// Canonical devolve o ID no formato whatsapp-web.js, preferindo o telefone quando o endereço é LID:
// primeiro o endereço alternativo que veio na mensagem, depois o LID store. Evita o mesmo contato
// aparecer no CRM como @lid e como @c.us (port do canonicalChatId do Node).
func (c Context) Canonical(primary, alt types.JID) string {
	return jid.ToWWebJS(c.CanonicalJID(primary, alt))
}

// CanonicalJID é o Canonical sem converter para texto.
func (c Context) CanonicalJID(primary, alt types.JID) types.JID {
	primary, alt = primary.ToNonAD(), alt.ToNonAD()
	if !jid.IsLID(primary) {
		return primary
	}
	if !alt.IsEmpty() && alt.Server == types.DefaultUserServer {
		return alt
	}
	if !c.MeLID.IsEmpty() && primary.User == c.MeLID.User && !c.Me.IsEmpty() {
		return c.Me.ToNonAD()
	}
	if c.Resolver != nil {
		if pn, ok := c.Resolver.PNForLID(primary); ok && !pn.IsEmpty() {
			return pn.ToNonAD()
		}
	}
	return primary
}

// IsMe diz se o JID é a própria conta (por telefone ou por LID).
func (c Context) IsMe(j types.JID) bool {
	if j.IsEmpty() {
		return false
	}
	return (!c.Me.IsEmpty() && j.User == c.Me.User && j.Server == c.Me.Server) ||
		(!c.MeLID.IsEmpty() && j.User == c.MeLID.User && j.Server == c.MeLID.Server)
}

// Source é a mensagem como o serviço a guarda: os endereços do whatsmeow e o proto cru.
type Source struct {
	ID           string
	Chat         types.JID
	Sender       types.JID
	SenderAlt    types.JID
	RecipientAlt types.JID
	FromMe       bool
	PushName     string
	Timestamp    int64
	Starred      bool
	// Message é o proto como chegou (com os envelopes de ephemeral/viewOnce, quando houver).
	Message *waE2E.Message
}

// SourceFromEvent monta o Source de um evento do whatsmeow (ao vivo ou vindo de ParseWebMessage).
func SourceFromEvent(evt *waEvents.Message) Source {
	message := evt.RawMessage
	if message == nil {
		message = evt.Message
	}
	info := evt.Info
	pushName := info.PushName
	if pushName == "" && info.VerifiedName != nil && info.VerifiedName.Details != nil {
		pushName = info.VerifiedName.Details.GetVerifiedName()
	}
	return Source{
		ID: string(info.ID), Chat: info.Chat.ToNonAD(), Sender: info.Sender.ToNonAD(),
		SenderAlt: info.SenderAlt.ToNonAD(), RecipientAlt: info.RecipientAlt.ToNonAD(),
		FromMe: info.IsFromMe, PushName: pushName, Timestamp: info.Timestamp.Unix(),
		Starred: evt.SourceWebMsg.GetStarred(), Message: message,
	}
}

// IsGroup diz se a conversa é um grupo.
func (s Source) IsGroup() bool { return s.Chat.Server == types.GroupServer }

// Remote devolve o ID canônico da conversa (o `id.remote` do whatsapp-web.js).
func (s Source) Remote(ctx Context) string {
	if s.IsGroup() {
		return jid.ToWWebJS(s.Chat)
	}
	alt := s.SenderAlt
	if s.FromMe {
		alt = s.RecipientAlt
	}
	return ctx.Canonical(s.Chat, alt)
}

// Author devolve o ID canônico de quem escreveu a mensagem (a própria conta, quando fromMe).
func (s Source) Author(ctx Context) string {
	if s.FromMe {
		return jid.ToWWebJS(ctx.Me.ToNonAD())
	}
	if s.IsGroup() {
		return ctx.Canonical(s.Sender, s.SenderAlt)
	}
	return s.Remote(ctx)
}

// QuotedMsg é o resumo da mensagem citada.
type QuotedMsg struct {
	Type   string `json:"type"`
	Body   string `json:"body"`
	Author string `json:"author,omitempty"`
}

// ProtocolKey aponta a mensagem alvo de uma revogação.
type ProtocolKey struct {
	ID     string `json:"id"`
	Remote string `json:"remote"`
	FromMe bool   `json:"fromMe"`
}

// MessageData é o `_data` do whatsapp-web.js.
type MessageData struct {
	ID                 events.MessageID `json:"id"`
	Body               string           `json:"body"`
	Type               string           `json:"type"`
	T                  int64            `json:"t"`
	From               string           `json:"from"`
	To                 string           `json:"to"`
	Author             string           `json:"author,omitempty"`
	NotifyName         string           `json:"notifyName,omitempty"`
	Ack                int              `json:"ack"`
	IsNewMsg           bool             `json:"isNewMsg"`
	Star               bool             `json:"star"`
	Broadcast          bool             `json:"broadcast"`
	FromMe             bool             `json:"fromMe"`
	LID                string           `json:"lid,omitempty"`
	Mimetype           string           `json:"mimetype,omitempty"`
	Size               uint64           `json:"size,omitempty"`
	Filename           string           `json:"filename,omitempty"`
	Caption            string           `json:"caption,omitempty"`
	Duration           string           `json:"duration,omitempty"`
	IsViewOnce         *bool            `json:"isViewOnce,omitempty"`
	QuotedMsg          *QuotedMsg       `json:"quotedMsg,omitempty"`
	QuotedStanzaID     string           `json:"quotedStanzaID,omitempty"`
	QuotedParticipant  *jid.WID         `json:"quotedParticipant,omitempty"`
	ProtocolMessageKey *ProtocolKey     `json:"protocolMessageKey,omitempty"`
}

// Message é a mensagem serializada (Message do whatsapp-web.js), com os mesmos campos do Node.
type Message struct {
	Data            MessageData      `json:"_data"`
	ID              events.MessageID `json:"id"`
	Ack             int              `json:"ack"`
	HasMedia        bool             `json:"hasMedia"`
	Body            string           `json:"body"`
	Type            string           `json:"type"`
	Timestamp       int64            `json:"timestamp"`
	From            string           `json:"from"`
	To              string           `json:"to"`
	Author          string           `json:"author,omitempty"`
	DeviceType      string           `json:"deviceType"`
	IsForwarded     bool             `json:"isForwarded"`
	ForwardingScore uint32           `json:"forwardingScore"`
	IsStatus        bool             `json:"isStatus"`
	IsStarred       bool             `json:"isStarred"`
	Broadcast       bool             `json:"broadcast"`
	FromMe          bool             `json:"fromMe"`
	HasQuotedMsg    bool             `json:"hasQuotedMsg"`
	HasReaction     bool             `json:"hasReaction"`
	Duration        string           `json:"duration,omitempty"`
	Location        *Location        `json:"location,omitempty"`
	VCards          []string         `json:"vCards"`
	MentionedIDs    []string         `json:"mentionedIds"`
	GroupMentions   []any            `json:"groupMentions"`
	IsGif           bool             `json:"isGif"`
	IsEphemeral     bool             `json:"isEphemeral"`
	Links           []any            `json:"links"`

	PollName             string       `json:"pollName,omitempty"`
	PollOptions          []PollOption `json:"pollOptions,omitempty"`
	AllowMultipleAnswers *bool        `json:"allowMultipleAnswers,omitempty"`
	SelectedButtonID     string       `json:"selectedButtonId,omitempty"`
	SelectedRowID        string       `json:"selectedRowId,omitempty"`

	ProtocolMessageKey *ProtocolKey `json:"protocolMessageKey,omitempty"`
}

// DefaultAck é o ack de uma mensagem sem recibo conhecido: 1 (servidor) para as nossas, 0 para as recebidas.
func DefaultAck(fromMe bool) int {
	if fromMe {
		return events.AckServer
	}
	return events.AckPending
}

// Serialize converte a mensagem para o formato do whatsapp-web.js, com o ack informado.
func Serialize(src Source, ctx Context, ack int) *Message {
	content := Describe(src.Message)
	isGroup := src.IsGroup()
	me := jid.ToWWebJS(ctx.Me.ToNonAD())
	remote := src.Remote(ctx)

	var participantJID types.JID
	if isGroup && !src.Sender.IsEmpty() {
		participantJID = ctx.CanonicalJID(src.Sender, src.SenderAlt)
	}
	participant := jid.ToWWebJS(participantJID)

	id := events.MessageID{FromMe: src.FromMe, Remote: remote, ID: src.ID}
	if isGroup && !src.FromMe {
		id.Serialized = events.SerializeMessageID(src.FromMe, remote, src.ID, participant)
	} else {
		id.Serialized = events.SerializeMessageID(src.FromMe, remote, src.ID, "")
	}
	if isGroup && participant != "" {
		id.Participant = jid.ToWID(participantJID)
	}

	from, to := remote, me
	if to == "" {
		to = remote
	}
	if src.FromMe {
		from, to = me, remote
	}
	author := ""
	if isGroup {
		author = participant
		if src.FromMe {
			author = me
		}
	}

	data := MessageData{
		ID: id, Body: content.Body, Type: content.Type, T: src.Timestamp, From: from, To: to, Author: author,
		NotifyName: src.PushName, Ack: ack, IsNewMsg: true, Star: src.Starred, FromMe: src.FromMe,
	}
	if !isGroup && jid.IsLID(src.Chat) {
		data.LID = jid.ToWWebJS(src.Chat)
	}
	if content.HasMedia {
		viewOnce := IsViewOnce(src.Message)
		data.Mimetype, data.Size, data.Filename = content.Mimetype, content.Size, content.Filename
		data.Caption, data.Duration, data.IsViewOnce = content.Caption, content.Duration, &viewOnce
	}

	info := content.ContextInfo
	hasQuoted := info.GetQuotedMessage() != nil
	if hasQuoted {
		quoted := Describe(info.GetQuotedMessage())
		data.QuotedMsg = &QuotedMsg{Type: quoted.Type, Body: quoted.Body}
		data.QuotedStanzaID = info.GetStanzaID()
		if parsed, ok := parseJID(info.GetParticipant()); ok {
			data.QuotedMsg.Author = ctx.Canonical(parsed, types.EmptyJID)
			data.QuotedParticipant = jid.ToWID(parsed.ToNonAD())
		}
	}

	mentioned := make([]string, 0, len(info.GetMentionedJID()))
	for _, raw := range info.GetMentionedJID() {
		if parsed, ok := parseJID(raw); ok {
			mentioned = append(mentioned, ctx.Canonical(parsed, types.EmptyJID))
		}
	}

	vcards := content.VCards
	if vcards == nil {
		vcards = []string{}
	}

	out := &Message{
		Data: data, ID: id, Ack: ack, HasMedia: content.HasMedia, Body: content.Body, Type: content.Type,
		Timestamp: src.Timestamp, From: from, To: to, Author: author, DeviceType: DeviceType(src.ID),
		IsForwarded: info.GetIsForwarded(), ForwardingScore: info.GetForwardingScore(),
		IsStatus:  jid.ToWWebJS(src.Chat) == jid.StatusBroadcast,
		IsStarred: src.Starred, FromMe: src.FromMe, HasQuotedMsg: hasQuoted, Duration: data.Duration,
		Location: content.Location, VCards: vcards, MentionedIDs: mentioned, GroupMentions: []any{},
		IsGif: content.IsGif, IsEphemeral: IsEphemeral(src.Message), Links: []any{},
		SelectedButtonID: content.SelectedButtonID, SelectedRowID: content.SelectedRowID,
	}
	if content.IsPoll {
		allowMultiple := content.AllowMultipleAnswers
		out.PollName, out.PollOptions, out.AllowMultipleAnswers = content.PollName, content.PollOptions, &allowMultiple
	}
	return out
}

// AsRevoked marca a mensagem de protocolo como `revoked`, apontando a mensagem apagada.
// É o formato que o ingest do CRM lê em message_revoke_everyone (`_data.protocolMessageKey.id`).
func (m *Message) AsRevoked(target ProtocolKey) *Message {
	m.Type, m.Data.Type = TypeRevoked, TypeRevoked
	m.ProtocolMessageKey, m.Data.ProtocolMessageKey = &target, &target
	return m
}

func parseJID(raw string) (types.JID, bool) {
	if raw == "" {
		return types.EmptyJID, false
	}
	parsed, err := types.ParseJID(raw)
	if err != nil || parsed.IsEmpty() {
		return types.EmptyJID, false
	}
	return parsed, true
}
