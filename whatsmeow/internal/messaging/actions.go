package messaging

import (
	"context"
	"strings"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/jid"
	"floume/wwebjs-whatsmeow/internal/media"
	"floume/wwebjs-whatsmeow/internal/msgstore"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

// unreadBatch é quantas mensagens recebidas o sendSeen confirma por vez (igual ao Node).
const unreadBatch = 20

// authorJID devolve o endereço do autor da mensagem para chaves de reação e revogação.
func authorJID(sess *Session, rec *msgstore.Record) types.JID {
	if rec.Source.FromMe {
		return sess.Me.ToNonAD()
	}
	if !rec.Source.Sender.IsEmpty() {
		return rec.Source.Sender
	}
	return rec.Source.Chat
}

// peerAlt devolve o telefone alternativo do contato da conversa, guardado na mensagem.
func peerAlt(rec *msgstore.Record) types.JID {
	if rec.Source.FromMe {
		return rec.Source.RecipientAlt
	}
	return rec.Source.SenderAlt
}

// React reage à mensagem com o emoji ("" remove a reação) e publica `message_reaction`.
func (s *Service) React(ctx context.Context, sessionID, chatID, messageID, reaction string) error {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return serr
	}
	chat := rec.Source.Chat
	message := sess.Client.BuildReaction(chat, authorJID(sess, rec), types.MessageID(rec.Source.ID), reaction)
	resp, err := sess.Client.SendMessage(ctx, chat, message)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao enviar reação")
		return ErrSendFailed
	}
	src := serialize.Source{ID: string(resp.ID), Chat: chat, Sender: sess.Me.ToNonAD(), RecipientAlt: peerAlt(rec), FromMe: true,
		Timestamp: s.now().Unix(), Message: message}
	if payload, ok := serialize.SerializeReaction(src, sess.Context(), rec.Source.FromMe); ok {
		sess.Publish(events.MessageReaction, events.MessageReactionData{Reaction: payload})
	}
	return nil
}

// Edit troca o texto (ou a legenda) de uma mensagem nossa e publica `message_edit`.
func (s *Service) Edit(ctx context.Context, sessionID, chatID, messageID, text string) (*serialize.Message, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return nil, serr
	}
	if rec.Revoked || rec.Source.Message == nil {
		return nil, ErrMessageNotFound
	}
	if !rec.Source.FromMe {
		return nil, ErrNotOwnMessage
	}
	if text == "" {
		return nil, ErrInvalidContent
	}
	edited := editedContent(rec.Source.Message, text)
	chat := rec.Source.Chat
	editMessage := sess.Client.BuildEdit(chat, types.MessageID(rec.Source.ID), edited)
	resp, err := sess.Client.SendMessage(ctx, chat, editMessage)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao editar mensagem")
		return nil, ErrSendFailed
	}
	// O chatstore recebe a edição como o protocolo de edição (sem o envelope EditedMessage).
	if inner := editMessage.GetEditedMessage().GetMessage(); inner != nil {
		editMessage = inner
	}
	s.notifyOwn(sess, chat, string(resp.ID), s.now(), editMessage)
	prevBody := serialize.Describe(rec.Source.Message).Body
	storeCtx, cancel := storeContext()
	defer cancel()
	if err := s.store.ReplaceContent(storeCtx, sess.ID, rec.ChatID, rec.Source.ID, edited); err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao gravar a edição")
	}
	rec.Source.Message = edited
	msg := serializeRecord(sess, rec)
	sess.Publish(events.MessageEdit, events.MessageEditData{Message: msg, NewBody: text, PrevBody: prevBody})
	return msg, nil
}

// editedContent devolve o conteúdo novo: mídia com legenda mantém a mídia e troca a legenda;
// o resto vira texto, preservando a citação da mensagem original.
func editedContent(original *waE2E.Message, text string) *waE2E.Message {
	content := proto.Clone(serialize.Unwrap(original)).(*waE2E.Message)
	switch {
	case content.GetImageMessage() != nil:
		content.ImageMessage.Caption = proto.String(text)
		return content
	case content.GetVideoMessage() != nil:
		content.VideoMessage.Caption = proto.String(text)
		return content
	case content.GetDocumentMessage() != nil:
		content.DocumentMessage.Caption = proto.String(text)
		return content
	}
	if info := content.GetExtendedTextMessage().GetContextInfo(); info != nil {
		return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: info}}
	}
	return &waE2E.Message{Conversation: proto.String(text)}
}

// Delete apaga a mensagem. Com everyone, apaga para todos e publica `message_revoke_everyone`.
// Sem everyone, a mensagem só sai do armazenamento do serviço: o whatsmeow não tem o patch de
// "apagar para mim", então o celular continua mostrando a mensagem.
func (s *Service) Delete(ctx context.Context, sessionID, chatID, messageID string, everyone bool) error {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return serr
	}
	if !everyone {
		if err := s.store.Delete(ctx, sess.ID, rec.ChatID, rec.Source.ID); err != nil {
			s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao apagar mensagem do armazenamento")
			return ErrOperationFailed
		}
		// Sai também da cópia do chatstore (fetchMessages). Nada vai ao WhatsApp.
		local := &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			Key:  &waCommon.MessageKey{RemoteJID: proto.String(rec.Source.Chat.String()), FromMe: proto.Bool(rec.Source.FromMe), ID: proto.String(rec.Source.ID)},
		}}
		s.notifyOwn(sess, rec.Source.Chat, rec.Source.ID, s.now(), local)
		return nil
	}
	chat := rec.Source.Chat
	// Mensagem nossa: remetente vazio. De terceiro (admin do grupo apagando): o autor.
	sender := types.EmptyJID
	if !rec.Source.FromMe {
		sender = authorJID(sess, rec)
	}
	message := sess.Client.BuildRevoke(chat, sender, types.MessageID(rec.Source.ID))
	resp, err := sess.Client.SendMessage(ctx, chat, message)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao apagar mensagem para todos")
		return ErrSendFailed
	}
	src := serialize.Source{ID: string(resp.ID), Chat: chat, Sender: sess.Me.ToNonAD(), RecipientAlt: peerAlt(rec), FromMe: true,
		Timestamp: s.now().Unix(), Message: message}
	s.notifyOwn(sess, chat, src.ID, s.now(), message)
	s.publishRevoke(sess, src, rec, rec.Source.ID)
	return nil
}

// Forward encaminha a mensagem para outra conversa, com a marca de encaminhada.
func (s *Service) Forward(ctx context.Context, sessionID, chatID, messageID, destinationChatID string) (*serialize.Message, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return nil, serr
	}
	to, err := serialize.ParseChatJID(destinationChatID)
	if err != nil {
		return nil, chatIDError(err)
	}
	original := serialize.Unwrap(rec.Source.Message)
	if original == nil || serialize.Describe(original).Key == "" {
		return nil, ErrMessageNotFound
	}
	content := proto.Clone(original).(*waE2E.Message)
	score := serialize.Describe(original).ContextInfo.GetForwardingScore() + 1
	// A citação e as menções da conversa de origem não acompanham o encaminhamento.
	serialize.SetContextInfo(content, &waE2E.ContextInfo{IsForwarded: proto.Bool(true), ForwardingScore: proto.Uint32(score)})
	return s.deliver(ctx, sess, to, content)
}

// MarkSeen confirma a leitura das últimas mensagens recebidas da conversa.
func (s *Service) MarkSeen(ctx context.Context, sessionID, chatID string) error {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return serr
	}
	chat, err := serialize.ParseChatJID(chatID)
	if err != nil {
		return chatNotFound(err)
	}
	canonical := sess.Context().Canonical(chat, types.EmptyJID)
	unread, err := s.store.Unread(ctx, sess.ID, canonical, unreadBatch)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao ler mensagens não lidas")
		return ErrOperationFailed
	}
	if len(unread) == 0 {
		return nil
	}
	// O recibo de leitura vai por remetente (em grupo, um por participante) e para o endereço em que
	// a mensagem chegou (que pode ser o LID, mesmo com o chatId em telefone).
	type target struct{ chat, sender types.JID }
	groups := make(map[target][]types.MessageID)
	var order []target
	for i := len(unread) - 1; i >= 0; i-- {
		rec := unread[i]
		key := target{chat: rec.Source.Chat}
		if rec.Source.IsGroup() {
			key.sender = rec.Source.Sender
		}
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], types.MessageID(rec.Source.ID))
	}
	for _, key := range order {
		if err := sess.Client.MarkRead(ctx, groups[key], s.now(), key.chat, key.sender); err != nil {
			s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Failed to send seen status")
			return ErrOperationFailed
		}
		ids := make([]string, 0, len(groups[key]))
		for _, id := range groups[key] {
			ids = append(ids, string(id))
		}
		if err := s.store.MarkRead(ctx, sess.ID, canonical, ids); err != nil {
			s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao gravar a leitura")
		}
	}
	return nil
}

// ChatState é o estado de digitação mostrado ao contato.
type ChatState string

const (
	StateTyping    ChatState = "typing"
	StateRecording ChatState = "recording"
	StateClear     ChatState = "clear"
)

// SetChatState mostra "digitando", "gravando áudio" ou limpa o estado na conversa.
func (s *Service) SetChatState(ctx context.Context, sessionID, chatID string, state ChatState) error {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return serr
	}
	chat, err := serialize.ParseChatJID(chatID)
	if err != nil {
		return chatNotFound(err)
	}
	presence, mediaKind := types.ChatPresenceComposing, types.ChatPresenceMediaText
	switch state {
	case StateRecording:
		mediaKind = types.ChatPresenceMediaAudio
	case StateClear:
		presence = types.ChatPresencePaused
	}
	if err := sess.Client.SendChatPresence(ctx, chat, presence, mediaKind); err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Str("state", string(state)).Msg("Falha ao enviar estado da conversa")
		return ErrOperationFailed
	}
	return nil
}

// chatNotFound responde como o chatController do Node quando o chatId não é uma conversa válida.
func chatNotFound(err error) *Error {
	if e := chatIDError(err); e == ErrNotSupported {
		return e
	}
	return ErrChatNotFound
}

// Star marca ou desmarca a mensagem como favorita (patch de app-state).
func (s *Service) Star(ctx context.Context, sessionID, chatID, messageID string, starred bool) error {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return serr
	}
	sender := types.EmptyJID
	if rec.Source.IsGroup() && !rec.Source.FromMe {
		sender = rec.Source.Sender
	}
	patch := appstate.BuildStar(rec.Source.Chat, sender, types.MessageID(rec.Source.ID), rec.Source.FromMe, starred)
	if err := sess.Client.SendAppState(ctx, patch); err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao marcar mensagem como favorita")
		return ErrOperationFailed
	}
	if err := s.store.SetStarred(ctx, sess.ID, rec.ChatID, rec.Source.ID, starred); err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao gravar a marca de favorita")
	}
	return nil
}

// DownloadedMedia é a mídia baixada de uma mensagem.
type DownloadedMedia struct {
	Mimetype string
	Filename string
	Data     []byte
}

// DownloadMedia baixa e decifra o anexo da mensagem.
func (s *Service) DownloadMedia(ctx context.Context, sessionID, chatID, messageID string) (*DownloadedMedia, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return nil, serr
	}
	att, ok := media.FindAttachment(rec.Source.Message)
	if !ok {
		return nil, ErrMediaNotFound
	}
	data, err := s.downloadAttachment(ctx, sess, rec.Source.ID, att)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Str("messageId", rec.Source.ID).Msg("Failed to download media")
		return nil, ErrDownloadFailed
	}
	return &DownloadedMedia{Mimetype: att.Mimetype, Filename: att.Filename, Data: data}, nil
}

// Get devolve a mensagem guardada, serializada.
func (s *Service) Get(ctx context.Context, sessionID, chatID, messageID string) (*serialize.Message, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return nil, serr
	}
	return serializeRecord(sess, rec), nil
}

// Quoted devolve a mensagem citada pela mensagem indicada; nil quando não cita nada ou a citada não
// está no armazenamento.
func (s *Service) Quoted(ctx context.Context, sessionID, chatID, messageID string) (*serialize.Message, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return nil, serr
	}
	stanzaID := serialize.Describe(rec.Source.Message).ContextInfo.GetStanzaID()
	if stanzaID == "" {
		return nil, nil
	}
	quoted, err := s.store.Lookup(ctx, sess.ID, rec.ChatID, stanzaID)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao ler a mensagem citada")
		return nil, ErrOperationFailed
	}
	if quoted == nil {
		return nil, nil
	}
	return serializeRecord(sess, quoted), nil
}

// Contact é o contato no formato do whatsapp-web.js, com o que o motor de mensagens sabe dele.
type Contact struct {
	ID          *jid.WID `json:"id"`
	Number      *string  `json:"number"`
	Name        string   `json:"name,omitempty"`
	Pushname    string   `json:"pushname,omitempty"`
	IsMe        bool     `json:"isMe"`
	IsUser      bool     `json:"isUser"`
	IsGroup     bool     `json:"isGroup"`
	IsWAContact bool     `json:"isWAContact"`
	IsMyContact bool     `json:"isMyContact"`
	IsBlocked   bool     `json:"isBlocked"`
}

// Author devolve o contato de quem escreveu a mensagem.
func (s *Service) Author(ctx context.Context, sessionID, chatID, messageID string) (*Contact, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	rec, serr := s.lookup(ctx, sess, chatID, messageID)
	if serr != nil {
		return nil, serr
	}
	sctx := sess.Context()
	author := sctx.CanonicalJID(authorJID(sess, rec), peerAlt(rec))
	if rec.Source.IsGroup() && !rec.Source.FromMe {
		author = sctx.CanonicalJID(rec.Source.Sender, rec.Source.SenderAlt)
	}
	contact := &Contact{ID: jid.ToWID(author), IsMe: rec.Source.FromMe, IsUser: true, IsWAContact: true}
	if !jid.IsLID(author) {
		number := author.User
		contact.Number = &number
	}
	if !rec.Source.FromMe {
		contact.Pushname = rec.Source.PushName
	}
	if sess.ContactName != nil {
		contact.Name = strings.TrimSpace(sess.ContactName(author))
		contact.IsMyContact = contact.Name != ""
	}
	return contact, nil
}

// List devolve as mensagens guardadas da conversa em ordem cronológica: as `limit` mais recentes
// (0 = todas) anteriores a beforeTS (0 = sem corte). É a leitura para o fetchMessages.
func (s *Service) List(ctx context.Context, sessionID, chatID string, limit int, beforeTS int64) ([]*serialize.Message, error) {
	sess, serr := s.session(sessionID)
	if serr != nil {
		return nil, serr
	}
	chat, err := serialize.ParseChatJID(chatID)
	if err != nil {
		return nil, chatNotFound(err)
	}
	recs, err := s.store.List(ctx, sess.ID, sess.Context().Canonical(chat, types.EmptyJID), limit, beforeTS)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao listar mensagens")
		return nil, ErrOperationFailed
	}
	out := make([]*serialize.Message, 0, len(recs))
	for i := range recs {
		out = append(out, serializeRecord(sess, &recs[i]))
	}
	return out, nil
}
