package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/media"
	"floume/wwebjs-whatsmeow/internal/msgstore"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// Tipos de conteúdo aceitos em /client/sendMessage e /message/reply (os mesmos do wwebjs em Node).
const (
	ContentString       = "string"
	ContentMedia        = "MessageMedia"
	ContentMediaFromURL = "MessageMediaFromURL"
	ContentLocation     = "Location"
	ContentContact      = "Contact"
	ContentPoll         = "Poll"
)

const (
	minPollOptions = 2
	maxPollOptions = 12
)

// MediaContent é o MessageMedia do whatsapp-web.js: mimetype, base64 e nome.
type MediaContent struct {
	Mimetype string `json:"mimetype"`
	Data     string `json:"data"`
	Filename string `json:"filename"`
}

// SendOptions são as opções de envio que o serviço atende.
type SendOptions struct {
	Caption             string            `json:"caption"`
	QuotedMessageID     string            `json:"quotedMessageId"`
	Mentions            []json.RawMessage `json:"mentions"`
	SendAudioAsVoice    bool              `json:"sendAudioAsVoice"`
	SendVideoAsGif      bool              `json:"sendVideoAsGif"`
	SendMediaAsDocument bool              `json:"sendMediaAsDocument"`
	SendMediaAsSticker  bool              `json:"sendMediaAsSticker"`
	Media               *MediaContent     `json:"media"`
}

// SendRequest é um pedido de envio.
type SendRequest struct {
	ChatID      string
	ContentType string
	Content     json.RawMessage
	Options     SendOptions
}

// Send envia uma mensagem (texto, mídia, mídia por URL, localização, contato ou enquete).
// Devolve a mensagem serializada e publica `message_create` e `message_ack` (1), uma vez por id.
func (s *Service) Send(ctx context.Context, sessionID string, req SendRequest) (*serialize.Message, error) {
	return s.send(ctx, sessionID, req, nil)
}

// Reply envia a mensagem como resposta à mensagem indicada. Se chatID vier vazio, responde na conversa
// da mensagem original.
func (s *Service) Reply(ctx context.Context, sessionID, messageID string, req SendRequest) (*serialize.Message, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	quoted, serr := s.lookup(ctx, sess, req.ChatID, messageID)
	if serr != nil {
		return nil, serr
	}
	if strings.TrimSpace(req.ChatID) == "" {
		req.ChatID = quoted.Source.Chat.String()
	}
	return s.send(ctx, sessionID, req, quoted)
}

func (s *Service) send(ctx context.Context, sessionID string, req SendRequest, quoted *msgstore.Record) (*serialize.Message, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	to, err := serialize.ParseChatJID(req.ChatID)
	if err != nil {
		return nil, chatIDError(err)
	}
	message, serr := s.buildContent(ctx, sess, req)
	if serr != nil {
		return nil, serr
	}

	if quoted == nil && strings.TrimSpace(req.Options.QuotedMessageID) != "" {
		// Igual ao Node: citação que não está no armazenamento é ignorada e a mensagem segue sem ela.
		if rec, lerr := s.store.Lookup(ctx, sess.ID, req.ChatID, req.Options.QuotedMessageID); lerr == nil && rec != nil {
			quoted = rec
		}
	}
	if info := contextInfo(sess, quoted, req.Options.Mentions); info != nil {
		serialize.SetContextInfo(message, info)
	}
	return s.deliver(ctx, sess, to, message)
}

// deliver envia o proto, guarda a mensagem e publica o eco (`message_create`) e o ack de servidor.
// O whatsmeow não devolve como evento o que este aparelho envia, então o eco sai daqui.
func (s *Service) deliver(ctx context.Context, sess *Session, to types.JID, message *waE2E.Message) (*serialize.Message, error) {
	resp, err := sess.Client.SendMessage(ctx, to, message)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Str("contentKey", serialize.Describe(message).Key).Msg("Falha ao enviar mensagem")
		return nil, ErrSendFailed
	}
	timestamp := resp.Timestamp.Unix()
	if resp.Timestamp.IsZero() {
		timestamp = s.now().Unix()
	}
	src := serialize.Source{ID: string(resp.ID), Chat: to, Sender: sess.Me.ToNonAD(), FromMe: true, Timestamp: timestamp, Message: message}
	rec := record(sess, src, events.AckServer)
	storeCtx, cancel := storeContext()
	defer cancel()
	if _, err := s.store.Insert(storeCtx, rec); err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao guardar a mensagem enviada")
	}
	s.notifyOwn(sess, to, src.ID, time.Unix(timestamp, 0), message)
	msg := serialize.Serialize(src, sess.Context(), events.AckServer)
	sess.Publish(events.MessageCreate, events.MessageData{Message: msg})
	sess.Publish(events.MessageAck, events.MessageAckData{Message: msg, Ack: events.AckServer})
	return msg, nil
}

func (s *Service) buildContent(ctx context.Context, sess *Session, req SendRequest) (*waE2E.Message, *Error) {
	opts := media.Options{
		Caption: req.Options.Caption, AsVoice: req.Options.SendAudioAsVoice, AsGif: req.Options.SendVideoAsGif,
		AsDocument: req.Options.SendMediaAsDocument, AsSticker: req.Options.SendMediaAsSticker,
	}
	switch req.ContentType {
	case ContentString:
		var text string
		if err := json.Unmarshal(req.Content, &text); err != nil {
			return nil, ErrInvalidContent
		}
		if req.Options.Media != nil {
			in, serr := decodeMedia(*req.Options.Media)
			if serr != nil {
				return nil, serr
			}
			opts.Caption = text
			return s.uploadMedia(ctx, sess, in, opts)
		}
		if text == "" {
			return nil, ErrInvalidContent
		}
		return &waE2E.Message{Conversation: proto.String(text)}, nil
	case ContentMedia:
		var content MediaContent
		if err := json.Unmarshal(req.Content, &content); err != nil {
			return nil, ErrInvalidContent
		}
		in, serr := decodeMedia(content)
		if serr != nil {
			return nil, serr
		}
		return s.uploadMedia(ctx, sess, in, opts)
	case ContentMediaFromURL:
		var url string
		if err := json.Unmarshal(req.Content, &url); err != nil {
			return nil, ErrInvalidContent
		}
		in, err := media.FetchURL(ctx, s.fetch, url, s.cfg.MaxAttachmentSize)
		if err != nil {
			return nil, s.fetchError(sess, err)
		}
		return s.uploadMedia(ctx, sess, in, opts)
	case ContentLocation:
		return buildLocation(req.Content)
	case ContentContact:
		return buildContact(sess, req.Content)
	case ContentPoll:
		return buildPoll(sess, req.Content)
	default:
		return nil, ErrInvalidContentType
	}
}

func decodeMedia(content MediaContent) (media.Input, *Error) {
	if strings.TrimSpace(content.Mimetype) == "" || content.Data == "" {
		return media.Input{}, ErrInvalidMedia
	}
	data, err := media.DecodeBase64(content.Data)
	if err != nil {
		return media.Input{}, ErrInvalidMedia
	}
	return media.Input{Data: data, Mimetype: content.Mimetype, Filename: content.Filename}, nil
}

func (s *Service) fetchError(sess *Session, err error) *Error {
	switch {
	case errors.Is(err, media.ErrInvalidURL):
		return ErrInvalidMediaURL
	case errors.Is(err, media.ErrInvalidURLProtocol):
		return ErrInvalidURLProtocol
	case errors.Is(err, media.ErrTooLarge):
		return ErrMediaTooLarge
	case errors.Is(err, media.ErrEmptyMedia):
		return ErrInvalidMedia
	default:
		// O erro pode trazer a URL (com token): fica só no log de debug.
		s.log.Warn().Str("sessionId", sess.ID).Msg("Falha ao baixar mídia por URL")
		s.log.Debug().Err(err).Str("sessionId", sess.ID).Msg("Detalhe da falha ao baixar mídia por URL")
		return ErrMediaURLFailed
	}
}

func (s *Service) uploadMedia(ctx context.Context, sess *Session, in media.Input, opts media.Options) (*waE2E.Message, *Error) {
	plan, err := media.Classify(in, opts)
	if err != nil {
		if errors.Is(err, media.ErrStickerNeedsWebp) {
			return nil, ErrStickerNeedsWebp
		}
		return nil, ErrInvalidMedia
	}
	var up whatsmeow.UploadResponse
	if up, err = sess.Client.Upload(ctx, in.Data, plan.UploadType); err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Str("kind", string(plan.Kind)).Int("bytes", len(in.Data)).Msg("Falha no upload de mídia")
		return nil, ErrUploadFailed
	}
	return media.Build(plan, in, opts, up), nil
}

type locationContent struct {
	Latitude    json.Number     `json:"latitude"`
	Longitude   json.Number     `json:"longitude"`
	Description json.RawMessage `json:"description"`
	Name        string          `json:"name"`
	Address     string          `json:"address"`
	URL         string          `json:"url"`
}

// buildLocation aceita `description` como texto ou como objeto { name, address, url }, igual ao Location do Node.
func buildLocation(raw json.RawMessage) (*waE2E.Message, *Error) {
	var content locationContent
	if err := json.Unmarshal(raw, &content); err != nil {
		return nil, ErrInvalidContent
	}
	lat, errLat := content.Latitude.Float64()
	lng, errLng := content.Longitude.Float64()
	if errLat != nil || errLng != nil || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return nil, ErrInvalidContent
	}
	name, address, url := content.Name, content.Address, content.URL
	if len(content.Description) > 0 {
		var text string
		var object struct{ Name, Address, URL string }
		if json.Unmarshal(content.Description, &text) == nil {
			if name == "" {
				name = text
			}
		} else if json.Unmarshal(content.Description, &object) == nil {
			name, address, url = firstNonEmpty(name, object.Name), firstNonEmpty(address, object.Address), firstNonEmpty(url, object.URL)
		}
	}
	location := &waE2E.LocationMessage{DegreesLatitude: proto.Float64(lat), DegreesLongitude: proto.Float64(lng)}
	if name != "" {
		location.Name = proto.String(name)
	}
	if address != "" {
		location.Address = proto.String(address)
	}
	if url != "" {
		location.URL = proto.String(url)
	}
	return &waE2E.Message{LocationMessage: location}, nil
}

func buildContact(sess *Session, raw json.RawMessage) (*waE2E.Message, *Error) {
	var content struct {
		ContactID string `json:"contactId"`
	}
	if err := json.Unmarshal(raw, &content); err != nil || strings.TrimSpace(content.ContactID) == "" {
		return nil, ErrInvalidContent
	}
	contact, err := serialize.ParseChatJID(content.ContactID)
	if err != nil || contact.Server == types.GroupServer {
		return nil, ErrInvalidContent
	}
	// O cartão leva o telefone: LID conhecido é trocado pelo número.
	contact = sess.Context().CanonicalJID(contact, types.EmptyJID)
	number := contact.User
	name := number
	if sess.ContactName != nil {
		name = firstNonEmpty(sess.ContactName(contact), number)
	}
	vcard := "BEGIN:VCARD\nVERSION:3.0\nFN:" + vcardEscape(name) + "\nTEL;type=CELL;type=VOICE;waid=" + number + ":+" + number + "\nEND:VCARD"
	return &waE2E.Message{ContactMessage: &waE2E.ContactMessage{DisplayName: proto.String(name), Vcard: proto.String(vcard)}}, nil
}

// vcardEscape impede que o nome do contato abra outra linha (outro campo) no cartão.
func vcardEscape(value string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(value)
}

func buildPoll(sess *Session, raw json.RawMessage) (*waE2E.Message, *Error) {
	var content struct {
		PollName    string            `json:"pollName"`
		PollOptions []json.RawMessage `json:"pollOptions"`
		Options     struct {
			AllowMultipleAnswers bool `json:"allowMultipleAnswers"`
		} `json:"options"`
	}
	if err := json.Unmarshal(raw, &content); err != nil {
		return nil, ErrInvalidContent
	}
	name := strings.TrimSpace(content.PollName)
	var values []string
	for _, option := range content.PollOptions {
		var text string
		var object struct{ Name string }
		if json.Unmarshal(option, &text) != nil {
			if json.Unmarshal(option, &object) != nil {
				return nil, ErrInvalidContent
			}
			text = object.Name
		}
		if text != "" {
			values = append(values, text)
		}
	}
	if name == "" || len(values) < minPollOptions || len(values) > maxPollOptions {
		return nil, ErrInvalidContent
	}
	selectable := 1
	if content.Options.AllowMultipleAnswers {
		selectable = len(values)
	}
	return sess.Client.BuildPollCreation(name, values, selectable), nil
}

// contextInfo monta a citação e as menções. nil quando não há nenhuma das duas.
func contextInfo(sess *Session, quoted *msgstore.Record, mentions []json.RawMessage) *waE2E.ContextInfo {
	info := &waE2E.ContextInfo{}
	used := false
	if quoted != nil {
		participant := quoted.Source.Sender
		if participant.IsEmpty() {
			participant = quoted.Source.Chat
			if quoted.Source.FromMe {
				participant = sess.Me
			}
		}
		content := &waE2E.Message{Conversation: proto.String("")}
		if original := serialize.Unwrap(quoted.Source.Message); original != nil {
			content = proto.Clone(original).(*waE2E.Message)
			// A citação não carrega a citação da mensagem citada.
			if content.Conversation == nil {
				serialize.SetContextInfo(content, nil)
			}
		}
		info.StanzaID = proto.String(quoted.Source.ID)
		info.Participant = proto.String(participant.ToNonAD().String())
		info.QuotedMessage = content
		used = true
	}
	for _, raw := range mentions {
		if jid, ok := mentionJID(raw); ok {
			info.MentionedJID = append(info.MentionedJID, jid.String())
			used = true
		}
	}
	if !used {
		return nil
	}
	return info
}

// mentionJID aceita o id como texto ou como objeto de contato ({ id: { _serialized } }).
func mentionJID(raw json.RawMessage) (types.JID, bool) {
	var id string
	if json.Unmarshal(raw, &id) != nil {
		var contact struct {
			ID struct {
				Serialized string `json:"_serialized"`
			} `json:"id"`
		}
		if json.Unmarshal(raw, &contact) != nil {
			return types.EmptyJID, false
		}
		id = contact.ID.Serialized
	}
	jid, err := serialize.ParseChatJID(id)
	if err != nil || jid.Server == types.GroupServer {
		return types.EmptyJID, false
	}
	return jid, true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
