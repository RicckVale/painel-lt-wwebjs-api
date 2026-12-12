package messaging

import (
	"context"
	"encoding/base64"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/media"
	"floume/wwebjs-whatsmeow/internal/msgstore"
	"floume/wwebjs-whatsmeow/internal/serialize"
)

type inboundKind int

const (
	inboundSkip inboundKind = iota
	inboundContent
	inboundReaction
	inboundProtocol
)

// decision é o que o motor concluiu sobre um evento de mensagem.
type decision struct {
	kind  inboundKind
	src   serialize.Source
	rec   msgstore.Record
	isNew bool
	msg   *serialize.Message
}

const storeTimeout = 10 * time.Second

func storeContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), storeTimeout)
}

// Message implementa events.MessageSerializer: é chamado pelo núcleo antes de publicar `message`
// (terceiros) ou `message_create` (nossas, enviadas pelo celular). ok=false impede a publicação:
// id já visto, reação, edição, revogação e mensagem sem conteúdo.
func (s *Service) Message(me types.JID, evt *waEvents.Message) (any, bool) {
	if evt == nil {
		return nil, false
	}
	sess, found := s.sessions.SessionByAccount(me)
	if !found {
		// Sem a sessão não há armazenamento nem LID store: serializa o que dá, sem deduplicar.
		d := classify(evt)
		if d.kind != inboundContent {
			return nil, false
		}
		return serialize.Serialize(d.src, serialize.Context{Me: me.ToNonAD()}, serialize.DefaultAck(d.src.FromMe)), true
	}
	d := s.ingest(sess, evt)
	s.decisions.Store(evt, d)
	if d.kind != inboundContent || !d.isNew {
		return nil, false
	}
	return d.msg, true
}

// AckTarget implementa events.MessageSerializer: a mensagem nossa a que o recibo se refere.
func (s *Service) AckTarget(me types.JID, receipt *waEvents.Receipt, id types.MessageID, ack int) any {
	fallback := func() any { return events.BasicSerializer{}.AckTarget(me, receipt, id, ack) }
	sess, found := s.sessions.SessionByAccount(me)
	if !found {
		return fallback()
	}
	ctx, cancel := storeContext()
	defer cancel()
	if _, _, err := s.store.SetAck(ctx, sess.ID, string(id), ack); err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao gravar ack")
	}
	rec, err := s.store.Find(ctx, sess.ID, string(id))
	if err != nil || rec == nil {
		return fallback()
	}
	// O payload leva o ack do recibo (é o que o núcleo publica em data.ack); o armazenamento guarda o maior.
	rec.Ack = ack
	return serializeRecord(sess, rec)
}

// classify separa o evento por tipo de conteúdo, sem tocar no armazenamento.
func classify(evt *waEvents.Message) *decision {
	info := evt.Info
	if info.ID == "" || info.Chat.Server == types.BroadcastServer || info.Chat.Server == types.NewsletterServer {
		return &decision{kind: inboundSkip}
	}
	src := serialize.SourceFromEvent(evt)
	switch serialize.Describe(src.Message).Key {
	case "":
		return &decision{kind: inboundSkip}
	case serialize.KeyReaction:
		return &decision{kind: inboundReaction, src: src}
	case serialize.KeyProtocol:
		return &decision{kind: inboundProtocol, src: src}
	default:
		return &decision{kind: inboundContent, src: src}
	}
}

// ingest classifica o evento e guarda a mensagem de conteúdo. isNew diz se o id nunca tinha sido visto.
func (s *Service) ingest(sess *Session, evt *waEvents.Message) *decision {
	d := classify(evt)
	if d.kind != inboundContent {
		return d
	}
	d.rec = record(sess, d.src, serialize.DefaultAck(d.src.FromMe))
	ctx, cancel := storeContext()
	defer cancel()
	isNew, err := s.store.Insert(ctx, d.rec)
	if err != nil {
		// Sem armazenamento a mensagem ainda precisa chegar ao CRM: melhor repetir do que perder.
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao guardar mensagem; publicando mesmo assim")
		isNew = true
	}
	d.isNew = isNew
	d.msg = serialize.Serialize(d.src, sess.Context(), d.rec.Ack)
	return d
}

// HandleEvent é o hook de eventos do whatsmeow (session.Manager.OnEvent). Roda depois do núcleo.
func (s *Service) HandleEvent(sess *Session, raw any) {
	switch evt := raw.(type) {
	case *waEvents.Message:
		s.onMessage(sess, evt)
	case *waEvents.HistorySync:
		data := evt.Data
		s.async(func() { s.ProcessHistory(sess, data) })
	case *waEvents.Connected:
		if sess.Account() == "" {
			return
		}
		ctx, cancel := storeContext()
		defer cancel()
		if err := s.store.PurgeOtherAccounts(ctx, sess.ID, sess.Account()); err != nil {
			s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao limpar mensagens de outra conta")
		}
	case *waEvents.LoggedOut:
		s.dropHistoryBatch(sess.ID)
		ctx, cancel := storeContext()
		defer cancel()
		if err := s.store.DeleteSession(ctx, sess.ID); err != nil {
			s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao apagar mensagens da sessão desvinculada")
		}
	}
}

func (s *Service) onMessage(sess *Session, evt *waEvents.Message) {
	var d *decision
	stored, viaSerializer := s.decisions.LoadAndDelete(evt)
	if viaSerializer {
		d = stored.(*decision)
	} else {
		// O núcleo não chamou o serializador (mensagem fora da janela): só guarda.
		d = s.ingest(sess, evt)
	}
	switch d.kind {
	case inboundReaction:
		s.publishReaction(sess, d.src)
	case inboundProtocol:
		s.handleProtocol(sess, d.src)
	case inboundContent:
		// O webhook `media` acompanha o `message` que o núcleo acabou de publicar (só mensagem recebida).
		if viaSerializer && d.isNew && !d.src.FromMe {
			s.publishMedia(sess, d.rec, d.msg)
		}
	}
}

// target procura a mensagem apontada por uma chave de reação, edição ou revogação.
func (s *Service) target(sess *Session, src serialize.Source, targetID string) *msgstore.Record {
	ctx, cancel := storeContext()
	defer cancel()
	rec, err := s.store.Lookup(ctx, sess.ID, src.Remote(sess.Context()), targetID)
	if err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao ler a mensagem alvo")
		return nil
	}
	return rec
}

func (s *Service) publishReaction(sess *Session, src serialize.Source) {
	key := serialize.Unwrap(src.Message).GetReactionMessage().GetKey()
	if key.GetID() == "" {
		return
	}
	targetFromMe := serialize.TargetFromMe(src, sess.Context(), key)
	if original := s.target(sess, src, key.GetID()); original != nil {
		targetFromMe = original.Source.FromMe
	}
	if reaction, ok := serialize.SerializeReaction(src, sess.Context(), targetFromMe); ok {
		sess.Publish(events.MessageReaction, events.MessageReactionData{Reaction: reaction})
	}
}

func (s *Service) handleProtocol(sess *Session, src serialize.Source) {
	protocol := serialize.Unwrap(src.Message).GetProtocolMessage()
	targetID := protocol.GetKey().GetID()
	if targetID == "" {
		return
	}
	switch protocol.GetType() {
	case waE2E.ProtocolMessage_REVOKE:
		s.publishRevoke(sess, src, s.target(sess, src, targetID), targetID)
	case waE2E.ProtocolMessage_MESSAGE_EDIT:
		if edited := protocol.GetEditedMessage(); edited != nil {
			s.publishEdit(sess, src, s.target(sess, src, targetID), targetID, edited)
		}
	}
}

// publishRevoke publica message_revoke_everyone. original é a mensagem apagada, quando conhecida.
func (s *Service) publishRevoke(sess *Session, src serialize.Source, original *msgstore.Record, targetID string) {
	sctx := sess.Context()
	key := serialize.ProtocolKey{ID: targetID, Remote: src.Remote(sctx)}
	var revoked any
	if original != nil {
		key.FromMe, key.Remote = original.Source.FromMe, original.ChatID
		if !original.Revoked {
			revoked = serializeRecord(sess, original)
			ctx, cancel := storeContext()
			defer cancel()
			if err := s.store.MarkRevoked(ctx, sess.ID, original.ChatID, targetID); err != nil {
				s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao marcar mensagem como apagada")
			}
		}
	} else {
		key.FromMe = serialize.TargetFromMe(src, sctx, serialize.Unwrap(src.Message).GetProtocolMessage().GetKey())
	}
	msg := serialize.Serialize(src, sctx, serialize.DefaultAck(src.FromMe)).AsRevoked(key)
	sess.Publish(events.MessageRevokeEveryone, events.MessageRevokeData{Message: msg, RevokedMsg: revoked})
}

// publishEdit publica message_edit e troca o conteúdo guardado.
func (s *Service) publishEdit(sess *Session, src serialize.Source, original *msgstore.Record, targetID string, edited *waE2E.Message) {
	newBody := serialize.Describe(edited).Body
	if original == nil || original.Revoked {
		target := src
		target.ID, target.Message = targetID, edited
		msg := serialize.Serialize(target, sess.Context(), serialize.DefaultAck(target.FromMe))
		sess.Publish(events.MessageEdit, events.MessageEditData{Message: msg, NewBody: newBody})
		return
	}
	// Só o autor edita a própria mensagem.
	if original.Source.FromMe != src.FromMe {
		s.log.Warn().Str("sessionId", sess.ID).Msg("Edição ignorada: remetente diferente do autor da mensagem")
		return
	}
	prevBody := serialize.Describe(original.Source.Message).Body
	ctx, cancel := storeContext()
	defer cancel()
	if err := s.store.ReplaceContent(ctx, sess.ID, original.ChatID, targetID, edited); err != nil {
		s.log.Error().Err(err).Str("sessionId", sess.ID).Msg("Falha ao gravar a edição")
	}
	original.Source.Message = edited
	sess.Publish(events.MessageEdit, events.MessageEditData{Message: serializeRecord(sess, original), NewBody: newBody, PrevBody: prevBody})
}

// publishMedia baixa o anexo da mensagem recebida e publica o webhook `media`, como o Node faz logo
// depois do `message` (a mídia expira no servidor do WhatsApp). Só para anexo menor que MAX_ATTACHMENT_SIZE.
func (s *Service) publishMedia(sess *Session, rec msgstore.Record, msg *serialize.Message) {
	if msg == nil || !msg.HasMedia || (s.cfg.MediaEnabled != nil && !s.cfg.MediaEnabled()) {
		return
	}
	att, ok := media.FindAttachment(rec.Source.Message)
	if !ok || int64(att.Size) >= s.cfg.MaxAttachmentSize {
		return
	}
	s.async(func() {
		s.mediaSem <- struct{}{}
		defer func() { <-s.mediaSem }()
		ctx, cancel := context.WithTimeout(context.Background(), s.cfg.QueryTimeout)
		defer cancel()
		data, err := s.downloadAttachment(ctx, sess, rec.Source.ID, att)
		if err != nil {
			s.log.Error().Err(err).Str("sessionId", sess.ID).Str("messageId", rec.Source.ID).Msg("Failed to download media")
			return
		}
		// O tamanho declarado no proto vem do remetente: confere o que chegou de fato.
		if int64(len(data)) >= s.cfg.MaxAttachmentSize {
			return
		}
		sess.Publish(events.Media, events.MediaData{
			MessageMedia: events.MessageMedia{Mimetype: att.Mimetype, Data: base64.StdEncoding.EncodeToString(data), Filename: media.FilenameFor(att, rec.Source.ID)},
			Message:      msg,
		})
	})
}
