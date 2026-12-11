// Package groupchat espelha src/controllers/groupChatController.js (rotas /groupChat/*) e as rotas de
// grupo do clientController.js (/client/createGroup, acceptInvite, getInviteInfo).
package groupchat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/handlers/common"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/jid"
	"floume/wwebjs-whatsmeow/internal/session"
)

// WA é a parte do *whatsmeow.Client que as rotas de grupo usam.
type WA interface {
	CreateGroup(ctx context.Context, req whatsmeow.ReqCreateGroup) (*types.GroupInfo, error)
	UpdateGroupParticipants(ctx context.Context, jid types.JID, participantChanges []types.JID, action whatsmeow.ParticipantChange) ([]types.GroupParticipant, error)
	GetGroupInviteLink(ctx context.Context, jid types.JID, reset bool) (string, error)
	JoinGroupWithLink(ctx context.Context, code string) (types.JID, error)
	GetGroupInfoFromLink(ctx context.Context, code string) (*types.GroupInfo, error)
	LeaveGroup(ctx context.Context, jid types.JID) error
	SetGroupName(ctx context.Context, jid types.JID, name string) error
	SetGroupTopic(ctx context.Context, jid types.JID, previousID, newID, topic string) error
	SetGroupAnnounce(ctx context.Context, jid types.JID, announce bool) error
	SetGroupLocked(ctx context.Context, jid types.JID, locked bool) error
	SetGroupPhoto(ctx context.Context, jid types.JID, avatar []byte) (string, error)
	GetGroupRequestParticipants(ctx context.Context, jid types.JID) ([]types.GroupParticipantRequest, error)
	UpdateGroupRequestParticipants(ctx context.Context, jid types.JID, participantChanges []types.JID, action whatsmeow.ParticipantRequestChange) ([]types.GroupParticipant, error)
}

// Backend devolve o cliente WhatsApp da sessão.
type Backend interface {
	WA(sessionID string) (WA, bool)
}

type liveBackend struct{ sessions *session.Manager }

func (b liveBackend) WA(sessionID string) (WA, bool) {
	client, ok := b.sessions.Client(sessionID)
	if !ok || client == nil {
		return nil, false
	}
	return client, true
}

const (
	notAGroup = "The chat is not a group" // texto do Node
	// Limites de entrada.
	maxSubjectLength     = 100
	maxDescriptionLength = 2048
	maxParticipants      = 1024
	addedMessage         = "The participant was added to the group successfully"
)

var inviteCodePattern = regexp.MustCompile(`^[0-9A-Za-z_-]{4,64}$`)

type handlers struct {
	backend Backend
	store   *chatstore.Service
	opts    common.Options
}

// Routes devolve as rotas de grupo usando as sessões e o store do serviço.
func Routes(deps httpapi.Deps) []httpapi.Route {
	return RoutesFor(liveBackend{deps.Sessions}, chatstore.For(deps), common.OptionsFrom(deps.Config, deps.Log))
}

// RoutesFor monta as rotas sobre qualquer Backend (usado nos testes).
func RoutesFor(backend Backend, store *chatstore.Service, opts common.Options) []httpapi.Route {
	h := &handlers{backend: backend, store: store, opts: opts}
	route := func(path string, handler http.HandlerFunc) httpapi.Route {
		return httpapi.Route{Method: http.MethodPost, Path: path + "/{sessionId}", Handler: handler, Session: httpapi.SessionConnected}
	}
	return []httpapi.Route{
		// Grupos no clientController.js
		route("/client/createGroup", h.createGroup),
		route("/client/acceptInvite", h.acceptInvite),
		route("/client/getInviteInfo", h.getInviteInfo),

		// groupChatController.js
		route("/groupChat/getClassInfo", h.getClassInfo),
		route("/groupChat/addParticipants", h.onGroup(h.participants(whatsmeow.ParticipantChangeAdd, "group_add_participants_failed"))),
		route("/groupChat/removeParticipants", h.onGroup(h.participants(whatsmeow.ParticipantChangeRemove, "group_remove_participants_failed"))),
		route("/groupChat/promoteParticipants", h.onGroup(h.participants(whatsmeow.ParticipantChangePromote, "group_promote_participants_failed"))),
		route("/groupChat/demoteParticipants", h.onGroup(h.participants(whatsmeow.ParticipantChangeDemote, "group_demote_participants_failed"))),
		route("/groupChat/getInviteCode", h.onGroup(h.inviteCode(false))),
		route("/groupChat/revokeInvite", h.onGroup(h.inviteCode(true))),
		route("/groupChat/leave", h.onGroup(h.leave)),
		route("/groupChat/setSubject", h.onGroup(h.setSubject)),
		route("/groupChat/setDescription", h.onGroup(h.setDescription)),
		route("/groupChat/setInfoAdminsOnly", h.onGroup(h.setInfoAdminsOnly)),
		route("/groupChat/setMessagesAdminsOnly", h.onGroup(h.setMessagesAdminsOnly)),
		route("/groupChat/setPicture", h.onGroup(h.setPicture)),
		route("/groupChat/deletePicture", h.onGroup(h.deletePicture)),
		route("/groupChat/getGroupMembershipRequests", h.onGroup(h.membershipRequests)),
		route("/groupChat/approveGroupMembershipRequests", h.onGroup(h.membership(whatsmeow.ParticipantChangeApprove, "group_approve_requests_failed"))),
		route("/groupChat/rejectGroupMembershipRequests", h.onGroup(h.membership(whatsmeow.ParticipantChangeReject, "group_reject_requests_failed"))),
		route("/groupChat/runMethod", common.NotSupported),
	}
}

// idList aceita uma lista de ids, um id só, ou objetos de contato ({ id: { _serialized } }).
type idList []string

func (l *idList) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var items []json.RawMessage
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return err
		}
	} else {
		items = []json.RawMessage{trimmed}
	}
	for _, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) > 0 && item[0] == '{' {
			var contact struct {
				ID struct {
					Serialized string `json:"_serialized"`
				} `json:"id"`
			}
			if err := json.Unmarshal(item, &contact); err != nil {
				return err
			}
			*l = append(*l, contact.ID.Serialized)
			continue
		}
		var text common.Text
		if err := json.Unmarshal(item, &text); err != nil {
			return err
		}
		*l = append(*l, string(text))
	}
	return nil
}

// groupBody reúne os campos que as rotas /groupChat/* recebem.
type groupBody struct {
	ChatID          common.Text `json:"chatId"`
	ParticipantIDs  idList      `json:"participantIds"`
	ContactIDs      idList      `json:"contactIds"`
	Subject         *string     `json:"subject"`
	Description     *string     `json:"description"`
	AdminsOnly      *bool       `json:"adminsOnly"`
	PictureMimeType string      `json:"pictureMimeType"`
	PictureData     string      `json:"pictureData"`
	Options         struct {
		RequesterIDs idList `json:"requesterIds"`
	} `json:"options"`
}

// request é uma operação sobre um grupo já validado.
type request struct {
	sessionID string
	wa        WA
	group     types.JID
	chatID    string
	body      groupBody
}

// errInvalid é um erro de entrada: vira 400 com o próprio texto.
type errInvalid string

func (e errInvalid) Error() string { return string(e) }

type action func(ctx context.Context, w http.ResponseWriter, req request) (code string, err error)

func (h *handlers) onGroup(run action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body groupBody
		if !h.opts.Decode(w, r, &body) {
			return
		}
		sessionID := httpapi.SessionID(r)
		group, ok := chatstore.ParseChatID(string(body.ChatID))
		if !ok || !chatstore.IsGroupJID(group) {
			httpapi.SendError(w, http.StatusInternalServerError, notAGroup)
			return
		}
		wa, ok := h.backend.WA(sessionID)
		if !ok {
			httpapi.SendError(w, http.StatusNotFound, chatstore.ErrSessionNotFound.Error())
			return
		}
		ctx, cancel := h.opts.Context(r)
		defer cancel()
		req := request{sessionID: sessionID, wa: wa, group: group, chatID: jid.ToWWebJS(group), body: body}
		if code, err := run(ctx, w, req); err != nil {
			h.fail(w, r, code, err)
		}
	}
}

// fail responde ao erro de uma operação: entrada inválida é 400; erros conhecidos do WhatsApp viram um
// código estável; o resto vira o código da operação. O texto interno do erro fica só no log.
func (h *handlers) fail(w http.ResponseWriter, r *http.Request, code string, err error) {
	var invalid errInvalid
	if errors.As(err, &invalid) {
		httpapi.SendError(w, http.StatusBadRequest, invalid.Error())
		return
	}
	switch {
	case errors.Is(err, whatsmeow.ErrGroupNotFound), errors.Is(err, whatsmeow.ErrIQNotFound):
		code = "group_not_found"
	case errors.Is(err, whatsmeow.ErrNotInGroup):
		code = "not_in_group"
	case errors.Is(err, whatsmeow.ErrGroupInviteLinkUnauthorized), errors.Is(err, whatsmeow.ErrIQNotAuthorized), errors.Is(err, whatsmeow.ErrIQForbidden):
		code = "group_not_authorized"
	case errors.Is(err, whatsmeow.ErrInviteLinkInvalid):
		code = "invite_link_invalid"
	case errors.Is(err, whatsmeow.ErrInviteLinkRevoked):
		code = "invite_link_revoked"
	case errors.Is(err, whatsmeow.ErrInvalidImageFormat):
		code = "invalid_image_format"
	}
	h.opts.Fail(w, r, code, err)
}

// parseUsers valida os ids de participantes: só pessoa (telefone ou LID).
func parseUsers(ids []string) ([]types.JID, error) {
	if len(ids) == 0 {
		return nil, errInvalid("participantIds is required")
	}
	if len(ids) > maxParticipants {
		return nil, errInvalid("too many participants")
	}
	out := make([]types.JID, 0, len(ids))
	for _, id := range ids {
		parsed, ok := chatstore.ParseChatID(id)
		if !ok || (!chatstore.IsUserJID(parsed) && parsed.Server != types.HiddenUserServer) {
			return nil, errInvalid("invalid participant id")
		}
		out = append(out, parsed)
	}
	return out, nil
}

// participantID é o id do participante no formato do Floume: o telefone quando o WhatsApp o informa.
func (h *handlers) participantID(ctx context.Context, sessionID string, p types.GroupParticipant) string {
	if !p.PhoneNumber.IsEmpty() {
		return jid.ToWWebJS(p.PhoneNumber.ToNonAD())
	}
	if jid.IsLID(p.JID) {
		if pn, ok := h.store.PNForLID(ctx, sessionID, p.JID); ok {
			return jid.ToWWebJS(pn.ToNonAD())
		}
	}
	return jid.ToWWebJS(p.JID.ToNonAD())
}

// ---- /client ----

func (h *handlers) clientWA(w http.ResponseWriter, r *http.Request) (WA, bool) {
	wa, ok := h.backend.WA(httpapi.SessionID(r))
	if !ok {
		httpapi.SendError(w, http.StatusNotFound, chatstore.ErrSessionNotFound.Error())
	}
	return wa, ok
}

func (h *handlers) createGroup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title        common.Text `json:"title"`
		Participants idList      `json:"participants"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	title := strings.TrimSpace(string(body.Title))
	if title == "" || len([]rune(title)) > maxSubjectLength {
		httpapi.SendError(w, http.StatusBadRequest, "invalid title")
		return
	}
	participants, err := parseUsers(body.Participants)
	if err != nil {
		h.fail(w, r, "", err)
		return
	}
	wa, ok := h.clientWA(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	sessionID := httpapi.SessionID(r)
	info, err := wa.CreateGroup(ctx, whatsmeow.ReqCreateGroup{Name: title, Participants: participants})
	if err != nil {
		h.fail(w, r, "group_create_failed", err)
		return
	}
	type participantResult struct {
		StatusCode     int    `json:"statusCode"`
		Message        string `json:"message"`
		IsGroupCreator bool   `json:"isGroupCreator"`
		IsInviteV4Sent bool   `json:"isInviteV4Sent"`
	}
	results := make(map[string]participantResult, len(info.Participants))
	for _, p := range info.Participants {
		result := participantResult{StatusCode: http.StatusOK, Message: addedMessage, IsGroupCreator: p.IsSuperAdmin}
		if p.Error != 0 {
			// O WhatsApp recusou este participante (privacidade, número inválido…): o grupo existe sem ele.
			result.StatusCode, result.Message = p.Error, strconv.Itoa(p.Error)
		}
		results[h.participantID(ctx, sessionID, p)] = result
	}
	_ = h.store.PatchChat(ctx, sessionID, jid.ToWWebJS(info.JID), chatstore.ChatPatch{Name: &title})
	common.OK(w, "response", map[string]any{"title": title, "gid": jid.ToWID(info.JID), "participants": results})
}

// inviteCodeFrom aceita o código ou o link inteiro (https://chat.whatsapp.com/<código>).
func inviteCodeFrom(raw string) (string, bool) {
	code := strings.TrimPrefix(strings.TrimSpace(raw), whatsmeow.InviteLinkPrefix)
	code, _, _ = strings.Cut(code, "?")
	return code, inviteCodePattern.MatchString(code)
}

func (h *handlers) decodeInvite(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		InviteCode common.Text `json:"inviteCode"`
	}
	if !h.opts.Decode(w, r, &body) {
		return "", false
	}
	code, ok := inviteCodeFrom(string(body.InviteCode))
	if !ok {
		httpapi.SendError(w, http.StatusBadRequest, "invalid inviteCode")
	}
	return code, ok
}

func (h *handlers) acceptInvite(w http.ResponseWriter, r *http.Request) {
	code, ok := h.decodeInvite(w, r)
	if !ok {
		return
	}
	wa, ok := h.clientWA(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	group, err := wa.JoinGroupWithLink(ctx, code)
	if err != nil {
		h.fail(w, r, "group_accept_invite_failed", err)
		return
	}
	common.OK(w, "acceptInvite", jid.ToWWebJS(group))
}

func (h *handlers) getInviteInfo(w http.ResponseWriter, r *http.Request) {
	code, ok := h.decodeInvite(w, r)
	if !ok {
		return
	}
	wa, ok := h.clientWA(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	info, err := wa.GetGroupInfoFromLink(ctx, code)
	if err != nil {
		h.fail(w, r, "group_invite_info_failed", err)
		return
	}
	common.OK(w, "inviteInfo", h.serializeGroup(ctx, httpapi.SessionID(r), info))
}

// serializeGroup usa o mapa LID → telefone da sessão para os participantes.
func (h *handlers) serializeGroup(ctx context.Context, sessionID string, info *types.GroupInfo) *chatstore.GroupMetadataJSON {
	return chatstore.SerializeGroup(ctx, sessionDirectory{h.store, sessionID}, info)
}

// sessionDirectory adapta o Service ao Directory só para a resolução de LID.
type sessionDirectory struct {
	store     *chatstore.Service
	sessionID string
}

func (d sessionDirectory) PNForLID(ctx context.Context, lid types.JID) (types.JID, bool) {
	return d.store.PNForLID(ctx, d.sessionID, lid)
}
func (sessionDirectory) LIDForPN(context.Context, types.JID) (types.JID, bool) {
	return types.EmptyJID, false
}
func (sessionDirectory) Contact(context.Context, types.JID) types.ContactInfo {
	return types.ContactInfo{}
}
func (sessionDirectory) AllContacts(context.Context) map[types.JID]types.ContactInfo {
	return nil
}

// ---- /groupChat ----

func (h *handlers) getClassInfo(w http.ResponseWriter, r *http.Request) {
	var body groupBody
	if !h.opts.Decode(w, r, &body) {
		return
	}
	if group, ok := chatstore.ParseChatID(string(body.ChatID)); !ok || !chatstore.IsGroupJID(group) {
		httpapi.SendError(w, http.StatusInternalServerError, notAGroup)
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	chat, err := h.store.ChatByID(ctx, httpapi.SessionID(r), string(body.ChatID))
	if err != nil {
		if !common.StoreError(w, err, http.StatusNotFound, chatstore.ErrChatNotFound.Error()) {
			h.opts.Fail(w, r, "group_lookup_failed", err)
		}
		return
	}
	common.OK(w, "chat", chat)
}

func (h *handlers) participants(change whatsmeow.ParticipantChange, failCode string) action {
	return func(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
		ids := req.body.ParticipantIDs
		if len(ids) == 0 {
			ids = req.body.ContactIDs
		}
		users, err := parseUsers(ids)
		if err != nil {
			return failCode, err
		}
		changed, err := req.wa.UpdateGroupParticipants(ctx, req.group, users, change)
		if err != nil {
			return failCode, err
		}
		h.store.InvalidateGroup(req.sessionID, req.chatID)
		type result struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		out := make(map[string]result, len(changed))
		for _, p := range changed {
			code := http.StatusOK
			if p.Error != 0 {
				code = p.Error
			}
			out[h.participantID(ctx, req.sessionID, p)] = result{Code: code, Message: strconv.Itoa(code)}
		}
		common.OK(w, "result", out)
		return "", nil
	}
}

// inviteCode: getInviteCode devolve o código atual em `inviteCode`; revokeInvite invalida o atual e
// devolve o novo em `result` (como o groupRevokeInvite do Baileys).
func (h *handlers) inviteCode(reset bool) action {
	return func(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
		link, err := req.wa.GetGroupInviteLink(ctx, req.group, reset)
		if err != nil {
			if reset {
				return "group_revoke_invite_failed", err
			}
			return "group_invite_code_failed", err
		}
		code := strings.TrimPrefix(link, whatsmeow.InviteLinkPrefix)
		if reset {
			common.OK(w, "result", code)
		} else {
			common.OK(w, "inviteCode", code)
		}
		return "", nil
	}
}

func (h *handlers) leave(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
	if err := req.wa.LeaveGroup(ctx, req.group); err != nil {
		return "group_leave_failed", err
	}
	h.store.InvalidateGroup(req.sessionID, req.chatID)
	common.OK(w, "result", true)
	return "", nil
}

func (h *handlers) setSubject(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
	if req.body.Subject == nil {
		return "", errInvalid("subject is required")
	}
	subject := strings.TrimSpace(*req.body.Subject)
	if subject == "" || len([]rune(subject)) > maxSubjectLength {
		return "", errInvalid("invalid subject")
	}
	if err := req.wa.SetGroupName(ctx, req.group, subject); err != nil {
		return "group_set_subject_failed", err
	}
	h.store.InvalidateGroup(req.sessionID, req.chatID)
	if err := h.store.PatchChat(ctx, req.sessionID, req.chatID, chatstore.ChatPatch{Name: &subject}); err != nil {
		return "group_set_subject_failed", err
	}
	common.OK(w, "result", true)
	return "", nil
}

func (h *handlers) setDescription(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
	if req.body.Description == nil {
		return "", errInvalid("description is required")
	}
	// Descrição vazia é válida: apaga a descrição do grupo.
	if len([]rune(*req.body.Description)) > maxDescriptionLength {
		return "", errInvalid("invalid description")
	}
	// Ids vazios: o whatsmeow busca o id anterior e gera o novo.
	if err := req.wa.SetGroupTopic(ctx, req.group, "", "", *req.body.Description); err != nil {
		return "group_set_description_failed", err
	}
	h.store.InvalidateGroup(req.sessionID, req.chatID)
	common.OK(w, "result", true)
	return "", nil
}

func adminsOnly(body groupBody) bool {
	// Como no Node, o padrão é true.
	return body.AdminsOnly == nil || *body.AdminsOnly
}

// setInfoAdminsOnly: só admins editam os dados do grupo ("locked" no WhatsApp).
func (h *handlers) setInfoAdminsOnly(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
	if err := req.wa.SetGroupLocked(ctx, req.group, adminsOnly(req.body)); err != nil {
		return "group_set_info_admins_only_failed", err
	}
	h.store.InvalidateGroup(req.sessionID, req.chatID)
	common.OK(w, "result", true)
	return "", nil
}

// setMessagesAdminsOnly: só admins enviam mensagens ("announce" no WhatsApp).
func (h *handlers) setMessagesAdminsOnly(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
	if err := req.wa.SetGroupAnnounce(ctx, req.group, adminsOnly(req.body)); err != nil {
		return "group_set_messages_admins_only_failed", err
	}
	h.store.InvalidateGroup(req.sessionID, req.chatID)
	common.OK(w, "result", true)
	return "", nil
}

func (h *handlers) setPicture(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.body.PictureData))
	if err != nil || len(data) == 0 {
		return "", errInvalid("invalid pictureData")
	}
	// O WhatsApp só aceita JPEG na foto do grupo. O tipo é conferido pelo conteúdo, não pelo mimetype informado.
	if http.DetectContentType(data) != "image/jpeg" {
		return "", errInvalid("picture must be a JPEG image")
	}
	if _, err := req.wa.SetGroupPhoto(ctx, req.group, data); err != nil {
		return "group_set_picture_failed", err
	}
	common.OK(w, "result", true)
	return "", nil
}

func (h *handlers) deletePicture(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
	if _, err := req.wa.SetGroupPhoto(ctx, req.group, nil); err != nil {
		return "group_delete_picture_failed", err
	}
	common.OK(w, "result", true)
	return "", nil
}

type membershipRequest struct {
	ID            *jid.WID `json:"id"`
	AddedBy       *jid.WID `json:"addedBy"`
	RequestMethod string   `json:"requestMethod,omitempty"`
	T             int64    `json:"t"`
}

func (h *handlers) pendingRequests(ctx context.Context, req request) ([]types.GroupParticipantRequest, error) {
	return req.wa.GetGroupRequestParticipants(ctx, req.group)
}

func (h *handlers) membershipRequests(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
	pending, err := h.pendingRequests(ctx, req)
	if err != nil {
		return "group_membership_requests_failed", err
	}
	out := make([]membershipRequest, 0, len(pending))
	for _, p := range pending {
		id := p.JID.ToNonAD()
		if jid.IsLID(id) {
			if pn, ok := h.store.PNForLID(ctx, req.sessionID, id); ok {
				id = pn.ToNonAD()
			}
		}
		out = append(out, membershipRequest{ID: jid.ToWID(id), T: p.RequestedAt.Unix()})
	}
	common.OK(w, "result", out)
	return "", nil
}

// membership aprova ou recusa pedidos de entrada. Sem requesterIds, vale para todos os pendentes.
func (h *handlers) membership(change whatsmeow.ParticipantRequestChange, failCode string) action {
	return func(ctx context.Context, w http.ResponseWriter, req request) (string, error) {
		type result struct {
			RequesterID string `json:"requesterId"`
			Message     string `json:"message"`
		}
		out := []result{}
		var users []types.JID
		if len(req.body.Options.RequesterIDs) > 0 {
			parsed, err := parseUsers(req.body.Options.RequesterIDs)
			if err != nil {
				return failCode, err
			}
			users = parsed
		} else {
			pending, err := h.pendingRequests(ctx, req)
			if err != nil {
				return failCode, err
			}
			for _, p := range pending {
				users = append(users, p.JID.ToNonAD())
			}
		}
		if len(users) == 0 {
			common.OK(w, "result", out)
			return "", nil
		}
		changed, err := req.wa.UpdateGroupRequestParticipants(ctx, req.group, users, change)
		if err != nil {
			return failCode, err
		}
		h.store.InvalidateGroup(req.sessionID, req.chatID)
		for _, p := range changed {
			message := ""
			if p.Error != 0 {
				message = strconv.Itoa(p.Error)
			}
			out = append(out, result{RequesterID: h.participantID(ctx, req.sessionID, p), Message: message})
		}
		common.OK(w, "result", out)
		return "", nil
	}
}
