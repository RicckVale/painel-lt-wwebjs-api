package chatstore

import (
	"context"
	"regexp"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/reflect/protoreflect"

	"floume/wwebjs-whatsmeow/internal/jid"
)

// legacyUserServer é o servidor de usuário no formato whatsapp-web.js.
const legacyUserServer = "c.us"

var jidUserPattern = regexp.MustCompile(`^[0-9A-Za-z._-]{1,64}$`)

// stripDevice tira o sufixo de device (":12") e de agente ("_1") do usuário de um JID de pessoa.
func stripDevice(user string) string {
	user, _, _ = strings.Cut(user, ":")
	user, _, _ = strings.Cut(user, "_")
	return user
}

func onlyDigits(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// ParseChatID converte o id que o CRM manda ('5511999999999@c.us', só dígitos, '...@s.whatsapp.net',
// '...@lid', '...@g.us', '...@newsletter') no JID do whatsmeow, sem device. É o toBaileysJid do Node,
// com a diferença de recusar o que não tem forma de JID em vez de repassar o texto.
func ParseChatID(id string) (types.JID, bool) {
	raw := strings.TrimSpace(id)
	if raw == "" {
		return types.EmptyJID, false
	}
	at := strings.LastIndex(raw, "@")
	if at < 0 {
		digits := onlyDigits(raw)
		if digits == "" || len(digits) > 20 {
			return types.EmptyJID, false
		}
		return types.NewJID(digits, types.DefaultUserServer), true
	}
	user, server := raw[:at], raw[at+1:]
	switch server {
	case legacyUserServer, types.DefaultUserServer:
		user, server = stripDevice(user), types.DefaultUserServer
	case types.HiddenUserServer:
		user = stripDevice(user)
	case types.GroupServer, types.NewsletterServer, types.BroadcastServer:
	default:
		return types.EmptyJID, false
	}
	if !jidUserPattern.MatchString(user) {
		return types.EmptyJID, false
	}
	return types.NewJID(user, server), true
}

// IsUserJID diz se o JID é de pessoa por telefone.
func IsUserJID(j types.JID) bool {
	return j.Server == types.DefaultUserServer || j.Server == types.LegacyUserServer
}

// IsGroupJID diz se o JID é de grupo.
func IsGroupJID(j types.JID) bool { return j.Server == types.GroupServer }

// IsNewsletterJID diz se o JID é de canal.
func IsNewsletterJID(j types.JID) bool { return j.Server == types.NewsletterServer }

// canonicalJID devolve a forma que o Floume conhece: o telefone quando o endereço é LID e o telefone
// é conhecido (pelo alternativo do evento ou pelo mapa LID do whatsmeow). Evita o mesmo contato
// aparecer no CRM como @lid e como @c.us.
func canonicalJID(ctx context.Context, dir Directory, primary, alt types.JID) types.JID {
	primary, alt = primary.ToNonAD(), alt.ToNonAD()
	if !jid.IsLID(primary) {
		return primary
	}
	if IsUserJID(alt) {
		return alt
	}
	if dir != nil {
		if pn, ok := dir.PNForLID(ctx, primary); ok {
			return pn.ToNonAD()
		}
	}
	return primary
}

// chatIDOf devolve o id de conversa (formato whatsapp-web.js) do JID já canônico.
func chatIDOf(j types.JID) string {
	return jid.ToWWebJS(j.ToNonAD())
}

// Campos do proto que não contam como conteúdo de mensagem.
var nonContentFields = map[protoreflect.Name]bool{
	"senderKeyDistributionMessage":               true,
	"fastRatchetKeySenderKeyDistributionMessage": true,
	"messageContextInfo":                         true,
	"protocolMessage":                            true,
	"reactionMessage":                            true,
	"encReactionMessage":                         true,
	"pollUpdateMessage":                          true,
	"keepInChatMessage":                          true,
	"pinInChatMessage":                           true,
}

// hasContent diz se a mensagem (já desembrulhada) tem algo para mostrar: texto, mídia, contato, enquete…
// Mensagem de protocolo, reação, chave de grupo e stub vazio não contam (mesma regra do contentKey do Node).
func hasContent(m *waE2E.Message) bool {
	if m == nil {
		return false
	}
	found := false
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if nonContentFields[fd.Name()] {
			return true
		}
		found = true
		return false
	})
	return found
}

// bodyOf devolve o texto pesquisável da mensagem: o texto, a legenda da mídia ou o nome do contato.
func bodyOf(m *waE2E.Message) string {
	switch {
	case m == nil:
		return ""
	case m.GetConversation() != "":
		return m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		return m.GetExtendedTextMessage().GetText()
	case m.GetImageMessage() != nil:
		return m.GetImageMessage().GetCaption()
	case m.GetVideoMessage() != nil:
		return m.GetVideoMessage().GetCaption()
	case m.GetDocumentMessage() != nil:
		return m.GetDocumentMessage().GetCaption()
	case m.GetContactMessage() != nil:
		return m.GetContactMessage().GetDisplayName()
	case m.GetPollCreationMessage() != nil:
		return m.GetPollCreationMessage().GetName()
	default:
		return ""
	}
}
