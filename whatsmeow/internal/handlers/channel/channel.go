// Package channel espelha src/controllers/channelController.js (rotas /channel/*) e as rotas de canal
// do clientController.js (/client/getChannels, getChannelByInviteCode, createChannel, subscribeToChannel,
// unsubscribeFromChannel, searchChannels).
//
// Canais (newsletter) não são usados pelo api/ hoje (prioridade P2 no contrato). Fica implementado o que
// o whatsmeow suporta: listar, consultar (por id ou convite), criar, seguir, deixar de seguir, silenciar,
// ler as mensagens, marcar como vistas e postar texto. O resto (editar nome, descrição, foto e reações,
// apagar, administradores, transferir e pesquisar) responde 501 not_supported_by_baileys.
//
// Canal não entra na lista de conversas (chatstore) nem gera webhook: as mensagens são lidas sob demanda.
package channel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/handlers/common"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/jid"
	"floume/wwebjs-whatsmeow/internal/serialize"
	"floume/wwebjs-whatsmeow/internal/session"
)

// WA é a parte do *whatsmeow.Client que as rotas de canal usam.
type WA interface {
	GetNewsletterInfo(ctx context.Context, jid types.JID) (*types.NewsletterMetadata, error)
	GetNewsletterInfoWithInvite(ctx context.Context, key string) (*types.NewsletterMetadata, error)
	GetSubscribedNewsletters(ctx context.Context) ([]*types.NewsletterMetadata, error)
	CreateNewsletter(ctx context.Context, params whatsmeow.CreateNewsletterParams) (*types.NewsletterMetadata, error)
	FollowNewsletter(ctx context.Context, jid types.JID) error
	UnfollowNewsletter(ctx context.Context, jid types.JID) error
	NewsletterToggleMute(ctx context.Context, jid types.JID, mute bool) error
	GetNewsletterMessages(ctx context.Context, jid types.JID, params *whatsmeow.GetNewsletterMessagesParams) ([]*types.NewsletterMessage, error)
	NewsletterMarkViewed(ctx context.Context, jid types.JID, serverIDs []types.MessageServerID) error
	SendMessage(ctx context.Context, to types.JID, message *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error)
}

// Backend devolve o cliente WhatsApp da sessão e o JID da conta.
type Backend interface {
	WA(sessionID string) (WA, types.JID, bool)
}

type liveBackend struct{ sessions *session.Manager }

func (b liveBackend) WA(sessionID string) (WA, types.JID, bool) {
	sess, ok := b.sessions.Get(sessionID)
	if !ok {
		return nil, types.EmptyJID, false
	}
	client := sess.Client()
	if client == nil {
		return nil, types.EmptyJID, false
	}
	return client, sess.Me(), true
}

const (
	// Textos do channelController.js.
	channelNotFound = "Channel not Found"
	notAChannel     = "The chat is not a channel"

	defaultFetchLimit = 50
	maxFetchLimit     = 100
	// sendSeen marca como vistas as últimas postagens do canal.
	seenBatch       = 20
	maxTitleLength  = 100
	maxDescLength   = 2048
	maxPictureBytes = 5 << 20
)

type handlers struct {
	backend Backend
	opts    common.Options
}

// Routes devolve as rotas de canal usando as sessões do serviço.
func Routes(deps httpapi.Deps) []httpapi.Route {
	return RoutesFor(liveBackend{deps.Sessions}, common.OptionsFrom(deps.Config, deps.Log))
}

// RoutesFor monta as rotas sobre qualquer Backend (usado nos testes).
func RoutesFor(backend Backend, opts common.Options) []httpapi.Route {
	h := &handlers{backend: backend, opts: opts}
	route := func(method, path string, handler http.HandlerFunc) httpapi.Route {
		return httpapi.Route{Method: method, Path: path + "/{sessionId}", Handler: handler, Session: httpapi.SessionConnected}
	}
	get, post := http.MethodGet, http.MethodPost
	routes := []httpapi.Route{
		// clientController.js
		route(get, "/client/getChannels", h.getChannels),
		route(post, "/client/getChannelByInviteCode", h.getByInvite),
		route(post, "/client/createChannel", h.create),
		route(post, "/client/subscribeToChannel", h.follow(true)),
		route(post, "/client/unsubscribeFromChannel", h.follow(false)),
		// channelController.js
		route(post, "/channel/getClassInfo", h.onChannel(h.getClassInfo)),
		route(post, "/channel/fetchMessages", h.onChannel(h.fetchMessages)),
		route(post, "/channel/sendMessage", h.onChannel(h.sendMessage)),
		route(post, "/channel/sendSeen", h.onChannel(h.sendSeen)),
		route(post, "/channel/mute", h.onChannel(h.mute(true))),
		route(post, "/channel/unmute", h.onChannel(h.mute(false))),
	}
	// Sem equivalente no whatsmeow (ou sem API pública): 501 do contrato.
	for _, path := range []string{
		"/client/searchChannels",
		"/channel/setSubject", "/channel/setDescription", "/channel/setProfilePicture", "/channel/setReactionSetting",
		"/channel/deleteChannel", "/channel/getSubscribers", "/channel/acceptChannelAdminInvite",
		"/channel/sendChannelAdminInvite", "/channel/revokeChannelAdminInvite", "/channel/demoteChannelAdmin",
		"/channel/transferChannelOwnership",
	} {
		routes = append(routes, route(post, path, common.NotSupported))
	}
	return routes
}

// ===== Formato de saída (Channel do whatsapp-web.js) =====

// Channel é o canal no formato do whatsapp-web.js.
type Channel struct {
	ID              *jid.WID        `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	IsChannel       bool            `json:"isChannel"`
	IsGroup         bool            `json:"isGroup"`
	IsReadOnly      bool            `json:"isReadOnly"`
	UnreadCount     int             `json:"unreadCount"`
	Timestamp       int64           `json:"timestamp"`
	IsMuted         bool            `json:"isMuted"`
	MuteExpiration  int64           `json:"muteExpiration"`
	ChannelMetadata ChannelMetadata `json:"channelMetadata"`
}

// ChannelMetadata traz o que o whatsmeow informa além do básico.
type ChannelMetadata struct {
	ID               *jid.WID `json:"id"`
	CreatedAtTs      int64    `json:"createdAtTs"`
	InviteCode       string   `json:"inviteCode"`
	SubscribersCount int      `json:"subscribersCount"`
	Verified         bool     `json:"verified"`
	// MembershipType: owner, admin, subscriber ou guest (sem relação com o canal).
	MembershipType string `json:"membershipType"`
	PictureURL     string `json:"pictureUrl,omitempty"`
}

func toChannel(meta *types.NewsletterMetadata) Channel {
	thread := meta.ThreadMeta
	role := types.NewsletterRoleGuest
	muted := false
	if meta.ViewerMeta != nil {
		if meta.ViewerMeta.Role != "" {
			role = meta.ViewerMeta.Role
		}
		muted = meta.ViewerMeta.Mute == types.NewsletterMuteOn
	}
	var created int64
	if !thread.CreationTime.IsZero() {
		created = thread.CreationTime.Unix()
	}
	picture := ""
	if thread.Picture != nil {
		picture = thread.Picture.URL
	}
	id := jid.ToWID(meta.ID)
	return Channel{
		ID:          id,
		Name:        thread.Name.Text,
		Description: thread.Description.Text,
		IsChannel:   true,
		// Só dono e administradores postam.
		IsReadOnly: role != types.NewsletterRoleOwner && role != types.NewsletterRoleAdmin,
		Timestamp:  created,
		IsMuted:    muted,
		ChannelMetadata: ChannelMetadata{
			ID: id, CreatedAtTs: created, InviteCode: thread.InviteCode, SubscribersCount: thread.SubscriberCount,
			Verified:       thread.VerificationState == types.NewsletterVerificationStateVerified,
			MembershipType: string(role), PictureURL: picture,
		},
	}
}

// serializeMessage monta a mensagem do canal no formato das mensagens do serviço.
func serializeMessage(channel, me types.JID, id string, fromMe bool, ts time.Time, message *waE2E.Message) *serialize.Message {
	src := serialize.Source{ID: id, Chat: channel, Sender: channel, FromMe: fromMe, Timestamp: ts.Unix(), Message: message}
	if fromMe {
		src.Sender = me
	}
	return serialize.Serialize(src, serialize.Context{Me: me.ToNonAD()}, serialize.DefaultAck(fromMe))
}

// ===== Entrada =====

// parseChannel valida o id de canal: vazio ou inválido é "Channel not Found" (404); id válido de outro
// tipo é "The chat is not a channel" (400), como no Node.
func parseChannel(raw string) (types.JID, int, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.Contains(raw, "@") {
		return types.EmptyJID, http.StatusNotFound, channelNotFound
	}
	parsed, err := types.ParseJID(raw)
	if err != nil || parsed.User == "" {
		return types.EmptyJID, http.StatusNotFound, channelNotFound
	}
	if parsed.Server != types.NewsletterServer {
		return types.EmptyJID, http.StatusBadRequest, notAChannel
	}
	return parsed, 0, ""
}

type channelBody struct {
	ChatID        common.Text     `json:"chatId"`
	ContentType   string          `json:"contentType"`
	Content       json.RawMessage `json:"content"`
	SearchOptions struct {
		Limit common.Int `json:"limit"`
	} `json:"searchOptions"`
}

type target struct {
	wa   WA
	me   types.JID
	jid  types.JID
	body channelBody
}

type channelAction func(ctx context.Context, w http.ResponseWriter, r *http.Request, t target)

// session devolve o cliente da sessão; sem ele responde session_not_found (a sessão saiu da memória
// entre o middleware e o handler).
func (h *handlers) session(w http.ResponseWriter, r *http.Request) (WA, types.JID, bool) {
	wa, me, ok := h.backend.WA(httpapi.SessionID(r))
	if !ok {
		httpapi.SendError(w, http.StatusNotFound, "session_not_found")
	}
	return wa, me, ok
}

// onChannel lê o corpo, valida o chatId de canal e roda a ação.
func (h *handlers) onChannel(run channelAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body channelBody
		if !h.opts.Decode(w, r, &body) {
			return
		}
		wa, me, ok := h.session(w, r)
		if !ok {
			return
		}
		channel, status, message := parseChannel(string(body.ChatID))
		if status != 0 {
			httpapi.SendError(w, status, message)
			return
		}
		ctx, cancel := h.opts.Context(r)
		defer cancel()
		run(ctx, w, r, target{wa: wa, me: me, jid: channel, body: body})
	}
}

// ===== /client =====

func (h *handlers) getChannels(w http.ResponseWriter, r *http.Request) {
	wa, _, ok := h.session(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	list, err := wa.GetSubscribedNewsletters(ctx)
	if err != nil {
		h.opts.Fail(w, r, "channel_list_failed", err)
		return
	}
	out := make([]Channel, 0, len(list))
	for _, meta := range list {
		if meta != nil {
			out = append(out, toChannel(meta))
		}
	}
	common.OK(w, "result", out)
}

func (h *handlers) getByInvite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InviteCode common.Text `json:"inviteCode"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	wa, _, ok := h.session(w, r)
	if !ok {
		return
	}
	code := strings.TrimPrefix(string(body.InviteCode), whatsmeow.NewsletterLinkPrefix)
	if code == "" || len(code) > 128 || strings.ContainsAny(code, "/?# ") {
		httpapi.SendError(w, http.StatusBadRequest, "inviteCode is required")
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	meta, err := wa.GetNewsletterInfoWithInvite(ctx, code)
	if err != nil {
		h.opts.Fail(w, r, "channel_info_failed", err)
		return
	}
	if meta == nil {
		common.OK(w, "result", nil)
		return
	}
	common.OK(w, "result", toChannel(meta))
}

type createBody struct {
	Title   common.Text `json:"title"`
	Options struct {
		Description common.Text `json:"description"`
		Picture     *struct {
			Mimetype string `json:"mimetype"`
			Data     string `json:"data"`
		} `json:"picture"`
	} `json:"options"`
}

// createResult é o retorno do client.createChannel do whatsapp-web.js.
type createResult struct {
	Title       string   `json:"title"`
	NID         *jid.WID `json:"nid"`
	InviteLink  string   `json:"inviteLink"`
	CreatedAtTs int64    `json:"createdAtTs"`
}

func (h *handlers) create(w http.ResponseWriter, r *http.Request) {
	var body createBody
	if !h.opts.Decode(w, r, &body) {
		return
	}
	wa, _, ok := h.session(w, r)
	if !ok {
		return
	}
	title, desc := string(body.Title), string(body.Options.Description)
	if title == "" || len([]rune(title)) > maxTitleLength {
		httpapi.SendError(w, http.StatusBadRequest, "title is required")
		return
	}
	if len([]rune(desc)) > maxDescLength {
		httpapi.SendError(w, http.StatusBadRequest, "invalid description")
		return
	}
	params := whatsmeow.CreateNewsletterParams{Name: title, Description: desc}
	if pic := body.Options.Picture; pic != nil && pic.Data != "" {
		data, err := base64.StdEncoding.DecodeString(pic.Data)
		// O WhatsApp só aceita JPEG na foto do canal; o tipo é conferido pelo conteúdo, não pelo mimetype.
		if err != nil || len(data) == 0 || len(data) > maxPictureBytes || http.DetectContentType(data) != "image/jpeg" {
			httpapi.SendError(w, http.StatusBadRequest, "invalid picture")
			return
		}
		params.Picture = data
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	meta, err := wa.CreateNewsletter(ctx, params)
	if err != nil || meta == nil {
		h.opts.Fail(w, r, "channel_create_failed", err)
		return
	}
	channel := toChannel(meta)
	result := createResult{Title: channel.Name, NID: channel.ID, CreatedAtTs: channel.ChannelMetadata.CreatedAtTs}
	if result.Title == "" {
		result.Title = title
	}
	if code := meta.ThreadMeta.InviteCode; code != "" {
		result.InviteLink = whatsmeow.NewsletterLinkPrefix + code
	}
	common.OK(w, "result", result)
}

func (h *handlers) follow(subscribe bool) http.HandlerFunc {
	code := "channel_unfollow_failed"
	if subscribe {
		code = "channel_follow_failed"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ChannelID common.Text `json:"channelId"`
		}
		if !h.opts.Decode(w, r, &body) {
			return
		}
		wa, _, ok := h.session(w, r)
		if !ok {
			return
		}
		channel, status, message := parseChannel(string(body.ChannelID))
		if status != 0 {
			httpapi.SendError(w, status, message)
			return
		}
		ctx, cancel := h.opts.Context(r)
		defer cancel()
		var err error
		if subscribe {
			err = wa.FollowNewsletter(ctx, channel)
		} else {
			err = wa.UnfollowNewsletter(ctx, channel)
		}
		if err != nil {
			h.opts.Fail(w, r, code, err)
			return
		}
		common.OK(w, "result", true)
	}
}

// ===== /channel =====

func (h *handlers) getClassInfo(ctx context.Context, w http.ResponseWriter, r *http.Request, t target) {
	meta, err := t.wa.GetNewsletterInfo(ctx, t.jid)
	if err != nil {
		h.opts.Fail(w, r, "channel_info_failed", err)
		return
	}
	if meta == nil {
		httpapi.SendError(w, http.StatusNotFound, channelNotFound)
		return
	}
	common.OK(w, "channel", toChannel(meta))
}

func fetchLimit(limit common.Int) int {
	if !limit.Set || limit.Value <= 0 {
		return defaultFetchLimit
	}
	return int(min(limit.Value, maxFetchLimit))
}

// fetchMessages devolve as últimas postagens do canal, da mais antiga para a mais nova. Postagem sem
// conteúdo (só contadores) fica de fora.
func (h *handlers) fetchMessages(ctx context.Context, w http.ResponseWriter, r *http.Request, t target) {
	list, err := t.wa.GetNewsletterMessages(ctx, t.jid, &whatsmeow.GetNewsletterMessagesParams{Count: fetchLimit(t.body.SearchOptions.Limit)})
	if err != nil {
		h.opts.Fail(w, r, "channel_messages_failed", err)
		return
	}
	out := make([]*serialize.Message, 0, len(list))
	for _, item := range list {
		if item == nil || item.Message == nil || serialize.Describe(item.Message).Key == "" {
			continue
		}
		id := string(item.MessageID)
		if id == "" {
			id = strconv.Itoa(int(item.MessageServerID))
		}
		out = append(out, serializeMessage(t.jid, t.me, id, false, item.Timestamp, item.Message))
	}
	common.OK(w, "messages", out)
}

func (h *handlers) sendSeen(ctx context.Context, w http.ResponseWriter, r *http.Request, t target) {
	list, err := t.wa.GetNewsletterMessages(ctx, t.jid, &whatsmeow.GetNewsletterMessagesParams{Count: seenBatch})
	if err != nil {
		h.opts.Fail(w, r, "channel_messages_failed", err)
		return
	}
	ids := make([]types.MessageServerID, 0, len(list))
	for _, item := range list {
		if item != nil && item.MessageServerID != 0 {
			ids = append(ids, item.MessageServerID)
		}
	}
	if len(ids) > 0 {
		if err := t.wa.NewsletterMarkViewed(ctx, t.jid, ids); err != nil {
			h.opts.Fail(w, r, "channel_seen_failed", err)
			return
		}
	}
	common.OK(w, "result", true)
}

func (h *handlers) mute(on bool) channelAction {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, t target) {
		if err := t.wa.NewsletterToggleMute(ctx, t.jid, on); err != nil {
			h.opts.Fail(w, r, "channel_mute_failed", err)
			return
		}
		common.OK(w, "result", true)
	}
}

// sendMessage posta texto no canal (contentType "string"). Mídia em canal usa outro upload
// (UploadNewsletter, sem criptografia) e ainda não é suportada: 501.
func (h *handlers) sendMessage(ctx context.Context, w http.ResponseWriter, r *http.Request, t target) {
	switch t.body.ContentType {
	case "string":
	case "MessageMedia", "MessageMediaFromURL", "Location", "Contact", "Poll":
		httpapi.SendNotSupported(w)
		return
	default:
		httpapi.SendError(w, http.StatusBadRequest, "invalid contentType")
		return
	}
	var text string
	if err := json.Unmarshal(t.body.Content, &text); err != nil || strings.TrimSpace(text) == "" {
		httpapi.SendError(w, http.StatusBadRequest, "invalid content")
		return
	}
	message := &waE2E.Message{Conversation: proto.String(text)}
	resp, err := t.wa.SendMessage(ctx, t.jid, message)
	if err != nil {
		h.opts.Fail(w, r, "channel_send_failed", err)
		return
	}
	ts := resp.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	common.OK(w, "message", serializeMessage(t.jid, t.me, string(resp.ID), true, ts, message))
}
