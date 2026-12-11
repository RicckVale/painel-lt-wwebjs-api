// Package serialize converte mensagens do whatsmeow para o JSON do whatsapp-web.js que o CRM lê.
// É o port de src/baileys/serialize.js: mesmos tipos, corpos e campos (contrato, seção 2.3).
package serialize

import (
	"strconv"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Chaves de conteúdo (nome do campo em waE2E.Message) que o serializador trata de forma própria.
const (
	KeyConversation = "conversation"
	KeyExtendedText = "extendedTextMessage"
	KeyImage        = "imageMessage"
	KeyVideo        = "videoMessage"
	KeyPTV          = "ptvMessage"
	KeyAudio        = "audioMessage"
	KeyDocument     = "documentMessage"
	KeySticker      = "stickerMessage"
	KeyLocation     = "locationMessage"
	KeyLiveLocation = "liveLocationMessage"
	KeyContact      = "contactMessage"
	KeyContacts     = "contactsArrayMessage"
	KeyPollUpdate   = "pollUpdateMessage"
	KeyReaction     = "reactionMessage"
	KeyProtocol     = "protocolMessage"
)

// Tipos de mensagem (MessageTypes do whatsapp-web.js).
const (
	TypeChat     = "chat"
	TypeRevoked  = "revoked"
	TypeProtocol = "protocol"
	TypeUnknown  = "unknown"
)

const maxUnwrapDepth = 6

// Unwrap desembrulha deviceSent/ephemeral/viewOnce/documentWithCaption/edited até o conteúdo real.
func Unwrap(m *waE2E.Message) *waE2E.Message {
	for i := 0; i < maxUnwrapDepth && m != nil; i++ {
		inner := unwrapOnce(m)
		if inner == nil {
			break
		}
		m = inner
	}
	return m
}

func unwrapOnce(m *waE2E.Message) *waE2E.Message {
	if inner := m.GetDeviceSentMessage().GetMessage(); inner != nil {
		return inner
	}
	for _, wrapper := range []*waE2E.FutureProofMessage{
		m.GetEphemeralMessage(),
		m.GetViewOnceMessage(),
		m.GetViewOnceMessageV2(),
		m.GetViewOnceMessageV2Extension(),
		m.GetDocumentWithCaptionMessage(),
		m.GetEditedMessage(),
		m.GetGroupMentionedMessage(),
		m.GetBotInvokeMessage(),
		m.GetLottieStickerMessage(),
		m.GetPollCreationMessageV4(),
	} {
		if inner := wrapper.GetMessage(); inner != nil {
			return inner
		}
	}
	return nil
}

// IsViewOnce diz se a mensagem crua veio dentro de um envelope de visualização única.
func IsViewOnce(raw *waE2E.Message) bool {
	if inner := raw.GetDeviceSentMessage().GetMessage(); inner != nil {
		raw = inner
	}
	if inner := raw.GetEphemeralMessage().GetMessage(); inner != nil {
		raw = inner
	}
	return raw.GetViewOnceMessage().GetMessage() != nil ||
		raw.GetViewOnceMessageV2().GetMessage() != nil ||
		raw.GetViewOnceMessageV2Extension().GetMessage() != nil
}

// IsEphemeral diz se a mensagem crua veio dentro de um envelope de mensagem temporária.
func IsEphemeral(raw *waE2E.Message) bool {
	if inner := raw.GetDeviceSentMessage().GetMessage(); inner != nil {
		raw = inner
	}
	return raw.GetEphemeralMessage().GetMessage() != nil
}

var ignoredKeys = map[protoreflect.Name]struct{}{
	"messageContextInfo":           {},
	"senderKeyDistributionMessage": {},
}

// contentField devolve o primeiro campo preenchido da mensagem (já desembrulhada), na ordem do proto,
// ignorando os campos de infraestrutura. Equivale ao contentKey do Node.
func contentField(m *waE2E.Message) protoreflect.FieldDescriptor {
	if m == nil {
		return nil
	}
	ref := m.ProtoReflect()
	fields := ref.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if _, skip := ignoredKeys[fd.Name()]; skip {
			continue
		}
		if ref.Has(fd) {
			return fd
		}
	}
	return nil
}

// Location é a localização no formato do whatsapp-web.js.
type Location struct {
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	Description string  `json:"description,omitempty"`
	Name        string  `json:"name,omitempty"`
	Address     string  `json:"address,omitempty"`
	URL         string  `json:"url,omitempty"`
}

// PollOption é uma opção de enquete.
type PollOption struct {
	Name    string `json:"name"`
	LocalID int    `json:"localId"`
}

// Content descreve o conteúdo de uma mensagem já desembrulhada.
type Content struct {
	// Key é o nome do campo preenchido em waE2E.Message ("" quando a mensagem não tem conteúdo).
	Key  string
	Type string
	Body string

	HasMedia bool
	Mimetype string
	Size     uint64
	Filename string
	Caption  string
	// Duration é a duração em segundos, como texto ("" quando o proto não traz o campo).
	Duration string
	IsGif    bool

	ContextInfo *waE2E.ContextInfo
	Location    *Location
	VCards      []string

	IsPoll               bool
	PollName             string
	PollOptions          []PollOption
	AllowMultipleAnswers bool

	SelectedButtonID string
	SelectedRowID    string
}

// Describe classifica a mensagem (crua ou já desembrulhada) como o messageType/messageBody do Node.
func Describe(raw *waE2E.Message) Content {
	m := Unwrap(raw)
	fd := contentField(m)
	if fd == nil {
		return Content{Type: TypeUnknown}
	}
	c := Content{Key: string(fd.Name()), Type: TypeUnknown}
	switch c.Key {
	case KeyConversation:
		c.Type, c.Body = TypeChat, m.GetConversation()
	case KeyExtendedText:
		ext := m.GetExtendedTextMessage()
		c.Type, c.Body, c.ContextInfo = TypeChat, ext.GetText(), ext.GetContextInfo()
	case KeyImage:
		img := m.GetImageMessage()
		c.Type, c.Body, c.Caption, c.ContextInfo = "image", img.GetCaption(), img.GetCaption(), img.GetContextInfo()
		c.media(img.GetMimetype(), img.GetFileLength(), "", nil)
	case KeyVideo, KeyPTV:
		vid := m.GetVideoMessage()
		if c.Key == KeyPTV {
			vid = m.GetPtvMessage()
		}
		c.Type, c.Body, c.Caption, c.ContextInfo = "video", vid.GetCaption(), vid.GetCaption(), vid.GetContextInfo()
		c.media(vid.GetMimetype(), vid.GetFileLength(), "", vid.Seconds)
		c.IsGif = c.Key == KeyVideo && vid.GetGifPlayback()
	case KeyAudio:
		audio := m.GetAudioMessage()
		c.Type, c.ContextInfo = "audio", audio.GetContextInfo()
		if audio.GetPTT() {
			c.Type = "ptt"
		}
		c.media(audio.GetMimetype(), audio.GetFileLength(), "", audio.Seconds)
	case KeyDocument:
		doc := m.GetDocumentMessage()
		c.Type, c.Body, c.Caption, c.ContextInfo = "document", doc.GetCaption(), doc.GetCaption(), doc.GetContextInfo()
		c.media(doc.GetMimetype(), doc.GetFileLength(), doc.GetFileName(), nil)
	case KeySticker:
		sticker := m.GetStickerMessage()
		c.Type, c.ContextInfo = "sticker", sticker.GetContextInfo()
		c.media(sticker.GetMimetype(), sticker.GetFileLength(), "", nil)
	case KeyLocation:
		loc := m.GetLocationMessage()
		c.Type, c.ContextInfo = "location", loc.GetContextInfo()
		c.Body = firstNonEmpty(loc.GetName(), loc.GetComment())
		c.Location = newLocation(loc.GetDegreesLatitude(), loc.GetDegreesLongitude(), loc.GetName(), loc.GetAddress(), loc.GetURL())
	case KeyLiveLocation:
		loc := m.GetLiveLocationMessage()
		c.Type, c.ContextInfo = "location", loc.GetContextInfo()
		c.Body = loc.GetCaption()
		c.Location = newLocation(loc.GetDegreesLatitude(), loc.GetDegreesLongitude(), "", "", "")
	case KeyContact:
		contact := m.GetContactMessage()
		c.Type, c.Body, c.ContextInfo = "vcard", contact.GetVcard(), contact.GetContextInfo()
		if contact.GetVcard() != "" {
			c.VCards = []string{contact.GetVcard()}
		}
	case KeyContacts:
		contacts := m.GetContactsArrayMessage()
		c.Type, c.Body, c.ContextInfo = "multi_vcard", contacts.GetDisplayName(), contacts.GetContextInfo()
		for _, contact := range contacts.GetContacts() {
			if contact.GetVcard() != "" {
				c.VCards = append(c.VCards, contact.GetVcard())
			}
		}
	case "pollCreationMessage", "pollCreationMessageV2", "pollCreationMessageV3", "pollCreationMessageV5", "pollCreationMessageV6":
		poll, _ := m.ProtoReflect().Get(fd).Message().Interface().(*waE2E.PollCreationMessage)
		c.Type, c.Body, c.ContextInfo = "poll_creation", poll.GetName(), poll.GetContextInfo()
		c.IsPoll, c.PollName = true, poll.GetName()
		c.PollOptions = make([]PollOption, 0, len(poll.GetOptions()))
		for i, option := range poll.GetOptions() {
			c.PollOptions = append(c.PollOptions, PollOption{Name: option.GetOptionName(), LocalID: i})
		}
		c.AllowMultipleAnswers = poll.GetSelectableOptionsCount() != 1
	case KeyPollUpdate:
		c.Type = "poll_update"
	case KeyReaction:
		c.Type, c.Body = "reaction", m.GetReactionMessage().GetText()
	case KeyProtocol:
		c.Type = TypeProtocol
		if m.GetProtocolMessage().GetType() == waE2E.ProtocolMessage_REVOKE {
			c.Type = TypeRevoked
		}
	case "buttonsResponseMessage":
		resp := m.GetButtonsResponseMessage()
		c.Type, c.ContextInfo = "buttons_response", resp.GetContextInfo()
		c.Body = firstNonEmpty(resp.GetSelectedDisplayText(), resp.GetSelectedButtonID())
		c.SelectedButtonID = resp.GetSelectedButtonID()
	case "templateButtonReplyMessage":
		resp := m.GetTemplateButtonReplyMessage()
		c.Type, c.ContextInfo = "buttons_response", resp.GetContextInfo()
		c.Body = firstNonEmpty(resp.GetSelectedDisplayText(), resp.GetSelectedID())
		c.SelectedButtonID = resp.GetSelectedID()
	case "listResponseMessage":
		resp := m.GetListResponseMessage()
		c.Type, c.ContextInfo = "list_response", resp.GetContextInfo()
		c.SelectedRowID = resp.GetSingleSelectReply().GetSelectedRowID()
		c.Body = firstNonEmpty(resp.GetTitle(), c.SelectedRowID)
	case "buttonsMessage":
		c.Type, c.Body, c.ContextInfo = "buttons", m.GetButtonsMessage().GetContentText(), m.GetButtonsMessage().GetContextInfo()
	case "templateMessage":
		c.Type, c.ContextInfo = "buttons", m.GetTemplateMessage().GetContextInfo()
	case "interactiveMessage":
		c.Type, c.ContextInfo = "buttons", m.GetInteractiveMessage().GetContextInfo()
	case "listMessage":
		list := m.GetListMessage()
		c.Type, c.ContextInfo = "list", list.GetContextInfo()
		c.Body = firstNonEmpty(list.GetDescription(), list.GetTitle())
	case "orderMessage":
		c.Type, c.ContextInfo = "order", m.GetOrderMessage().GetContextInfo()
	case "productMessage":
		c.Type, c.ContextInfo = "product", m.GetProductMessage().GetContextInfo()
	case "groupInviteMessage":
		c.Type, c.ContextInfo = "groups_v4_invite", m.GetGroupInviteMessage().GetContextInfo()
	case "call", "bcallMessage":
		c.Type = "call_log"
	}
	return c
}

func (c *Content) media(mimetype string, size uint64, filename string, seconds *uint32) {
	c.HasMedia, c.Mimetype, c.Size, c.Filename = true, mimetype, size, filename
	if seconds != nil {
		c.Duration = strconv.FormatUint(uint64(*seconds), 10)
	}
}

func newLocation(lat, lng float64, name, address, url string) *Location {
	description := name
	if name != "" && address != "" {
		description = name + "\n" + address
	} else if name == "" {
		description = address
	}
	return &Location{Latitude: lat, Longitude: lng, Description: description, Name: name, Address: address, URL: url}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// SetContextInfo grava o ContextInfo no conteúdo da mensagem (resposta, menções, encaminhada).
// Texto simples (`conversation`) vira extendedTextMessage, que é quem carrega contexto.
// Devolve false quando o tipo de conteúdo não aceita ContextInfo.
func SetContextInfo(m *waE2E.Message, info *waE2E.ContextInfo) bool {
	if m == nil {
		return false
	}
	if m.Conversation != nil {
		m.ExtendedTextMessage = &waE2E.ExtendedTextMessage{Text: m.Conversation}
		m.Conversation = nil
	}
	fd := contentField(m)
	if fd == nil || fd.Kind() != protoreflect.MessageKind {
		return false
	}
	ctxField := fd.Message().Fields().ByName("contextInfo")
	if ctxField == nil || ctxField.Kind() != protoreflect.MessageKind {
		return false
	}
	inner := m.ProtoReflect().Mutable(fd).Message()
	if info == nil {
		inner.Clear(ctxField)
		return true
	}
	inner.Set(ctxField, protoreflect.ValueOfMessage(info.ProtoReflect()))
	return true
}
