package serialize

import (
	"errors"
	"regexp"
	"strings"

	"go.mau.fi/whatsmeow/types"
)

// ParsedMessageID é um id de mensagem recebido pela API: puro (`3EB0…`) ou serializado
// (`true_5511…@c.us_3EB0…[_participante]`).
type ParsedMessageID struct {
	// HasKey é true quando o id veio serializado (FromMe e Remote são conhecidos).
	HasKey      bool
	FromMe      bool
	Remote      string
	ID          string
	Participant string
}

var serializedIDPattern = regexp.MustCompile(`^(true|false)_([^_]+@[^_]+)_([^_]+)(?:_(.+))?$`)

// ParseMessageID aceita as duas formas de id (igual ao parseMessageId do Node).
func ParseMessageID(value string) ParsedMessageID {
	raw := strings.TrimSpace(value)
	if match := serializedIDPattern.FindStringSubmatch(raw); match != nil {
		return ParsedMessageID{HasKey: true, FromMe: match[1] == "true", Remote: match[2], ID: match[3], Participant: match[4]}
	}
	return ParsedMessageID{ID: raw}
}

// DeviceType infere o aparelho de origem pelo formato do id, como o whatsapp-web.js faz.
func DeviceType(id string) string {
	switch {
	case len(id) > 21:
		return "android"
	case strings.HasPrefix(id, "3A"):
		return "ios"
	case strings.HasPrefix(id, "3EB0"), strings.HasPrefix(id, "BAE5"):
		return "web"
	default:
		return "unknown"
	}
}

var (
	// ErrChatIDRequired: chatId vazio.
	ErrChatIDRequired = errors.New("chatId is required")
	// ErrInvalidChatID: chatId que não é pessoa, LID nem grupo.
	ErrInvalidChatID = errors.New("invalid chatId")
	// ErrChannelNotSupported: canais (newsletter) não são atendidos por este serviço.
	ErrChannelNotSupported = errors.New("not_supported_by_baileys")
)

// ParseChatJID converte o chatId do CRM (`5511…@c.us`, só dígitos, `…@lid`, `…@g.us`) no JID do whatsmeow.
func ParseChatJID(chatID string) (types.JID, error) {
	raw := strings.TrimSpace(chatID)
	if raw == "" {
		return types.EmptyJID, ErrChatIDRequired
	}
	at := strings.LastIndex(raw, "@")
	if at < 0 {
		digits := onlyDigits(raw)
		if digits == "" {
			return types.EmptyJID, ErrInvalidChatID
		}
		return types.NewJID(digits, types.DefaultUserServer), nil
	}
	user, server := raw[:at], raw[at+1:]
	switch server {
	case "c.us", types.DefaultUserServer:
		user = stripDevice(user)
		if onlyDigits(user) != user || user == "" {
			return types.EmptyJID, ErrInvalidChatID
		}
		return types.NewJID(user, types.DefaultUserServer), nil
	case types.HiddenUserServer:
		user = stripDevice(user)
		if user == "" {
			return types.EmptyJID, ErrInvalidChatID
		}
		return types.NewJID(user, types.HiddenUserServer), nil
	case types.GroupServer:
		if user == "" {
			return types.EmptyJID, ErrInvalidChatID
		}
		return types.NewJID(user, types.GroupServer), nil
	case types.NewsletterServer:
		return types.EmptyJID, ErrChannelNotSupported
	default:
		return types.EmptyJID, ErrInvalidChatID
	}
}

// stripDevice remove o sufixo de aparelho (":12") e de agente ("_1") do usuário.
func stripDevice(user string) string {
	if i := strings.IndexByte(user, ':'); i >= 0 {
		user = user[:i]
	}
	if i := strings.IndexByte(user, '_'); i >= 0 {
		user = user[:i]
	}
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
