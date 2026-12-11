// Package client espelha as rotas de conta e conexão do src/controllers/clientController.js que não são de
// conversa, contato, grupo nem canal: getClassInfo, getState, getWWebVersion, recado, nome, foto de perfil,
// presença e as rotas que já eram 501 no Baileys (auto-download, janelas da interface, resetState, runMethod).
package client

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	wastore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"

	"floume/wwebjs-whatsmeow/internal/handlers/common"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/jid"
	"floume/wwebjs-whatsmeow/internal/session"
)

// Engine identifica o motor em sessionInfo.engine (o Baileys respondia "baileys").
const Engine = "whatsmeow"

// WA é a parte do *whatsmeow.Client que as rotas de conta usam.
type WA interface {
	SetStatusMessage(ctx context.Context, status types.SetStatusInput) error
	SendPresence(ctx context.Context, state types.Presence) error
	SendAppState(ctx context.Context, patch appstate.PatchInfo) error
	SetGroupPhoto(ctx context.Context, jid types.JID, avatar []byte) (string, error)
}

// Account são os dados da conta pareada que o getClassInfo devolve.
type Account struct {
	PushName string
	Platform string
	ID       types.JID
	LID      types.JID
}

// Backend dá acesso à sessão: cliente WhatsApp, dados da conta e estado.
type Backend interface {
	WA(sessionID string) (WA, bool)
	Account(sessionID string) (Account, bool)
	// State devolve o estado da sessão em memória (STARTING, UNPAIRED, OPENING, CONNECTED, CONFLICT).
	State(sessionID string) (string, bool)
}

type liveBackend struct{ sessions *session.Manager }

func (b liveBackend) WA(sessionID string) (WA, bool) {
	client, ok := b.sessions.Client(sessionID)
	if !ok || client == nil {
		return nil, false
	}
	return client, true
}

func (b liveBackend) Account(sessionID string) (Account, bool) {
	client, ok := b.sessions.Client(sessionID)
	if !ok || client == nil || client.Store == nil {
		return Account{}, false
	}
	device := client.Store
	account := Account{PushName: device.PushName, Platform: device.Platform, LID: device.GetLID()}
	if device.ID != nil {
		account.ID = device.ID.ToNonAD()
	}
	if device.BusinessName != "" && account.PushName == "" {
		account.PushName = device.BusinessName
	}
	return account, true
}

func (b liveBackend) State(sessionID string) (string, bool) {
	s, ok := b.sessions.Get(sessionID)
	if !ok {
		return "", false
	}
	return string(s.State()), true
}

type handlers struct {
	backend Backend
	opts    common.Options
}

// Routes devolve as rotas de conta usando as sessões do serviço.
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
	return []httpapi.Route{
		route(get, "/client/getClassInfo", h.classInfo),
		// getState só valida o nome no Node (sessionNameValidation): responde também com a sessão desconectada.
		{Method: get, Path: "/client/getState/{sessionId}", Handler: h.state, Session: httpapi.SessionName},
		route(get, "/client/getWWebVersion", h.version),
		route(post, "/client/setStatus", h.setStatus),
		route(post, "/client/setDisplayName", h.setDisplayName),
		route(post, "/client/setProfilePicture", h.setProfilePicture),
		route(http.MethodDelete, "/client/deleteProfilePicture", h.deleteProfilePicture),
		route(post, "/client/sendPresenceAvailable", h.presence(types.PresenceAvailable)),
		route(post, "/client/sendPresenceUnavailable", h.presence(types.PresenceUnavailable)),
		// Sem equivalente no whatsmeow. Já eram 501 no Baileys, exceto setBackgroundSync (ver whatsmeow.md).
		route(post, "/client/setAutoDownloadAudio", common.NotSupported),
		route(post, "/client/setAutoDownloadDocuments", common.NotSupported),
		route(post, "/client/setAutoDownloadPhotos", common.NotSupported),
		route(post, "/client/setAutoDownloadVideos", common.NotSupported),
		route(post, "/client/setBackgroundSync", common.NotSupported),
		route(post, "/client/openChatWindow", common.NotSupported),
		route(post, "/client/openChatWindowAt", common.NotSupported),
		route(post, "/client/resetState", common.NotSupported),
		route(post, "/client/runMethod", common.NotSupported),
	}
}

func sessionNotFound(w http.ResponseWriter) {
	httpapi.SendError(w, http.StatusNotFound, "session_not_found")
}

type sessionInfo struct {
	PushName string   `json:"pushname"`
	WID      *jid.WID `json:"wid"`
	Me       *jid.WID `json:"me"`
	LID      *jid.WID `json:"lid,omitempty"`
	Platform string   `json:"platform"`
	Engine   string   `json:"engine"`
}

// classInfo: {success, sessionInfo:{pushname, wid, me, lid, platform, engine}}. O api/ lê pushname,
// wid.user (ou me.user) e platform.
func (h *handlers) classInfo(w http.ResponseWriter, r *http.Request) {
	account, ok := h.backend.Account(httpapi.SessionID(r))
	if !ok {
		sessionNotFound(w)
		return
	}
	info := sessionInfo{
		PushName: account.PushName,
		WID:      jid.ToWID(account.ID),
		Me:       jid.ToWID(account.ID),
		LID:      jid.ToWID(account.LID),
		Platform: account.Platform,
		Engine:   Engine,
	}
	if info.Platform == "" {
		info.Platform = Engine
	}
	common.OK(w, "sessionInfo", info)
}

// state: {success, state}. Sessão fora da memória responde 404 session_not_found (o Node estourava 500).
func (h *handlers) state(w http.ResponseWriter, r *http.Request) {
	state, ok := h.backend.State(httpapi.SessionID(r))
	if !ok {
		sessionNotFound(w)
		return
	}
	common.OK(w, "state", state)
}

// version: versão do protocolo WhatsApp Web que o whatsmeow anuncia (vem do go.mod do whatsmeow).
func (h *handlers) version(w http.ResponseWriter, _ *http.Request) {
	common.OK(w, "result", wastore.GetWAVersion().String())
}

// withWA resolve o cliente da sessão e roda a ação com o teto de tempo das consultas.
func (h *handlers) withWA(w http.ResponseWriter, r *http.Request, run func(ctx context.Context, wa WA) (string, error)) {
	wa, ok := h.backend.WA(httpapi.SessionID(r))
	if !ok {
		sessionNotFound(w)
		return
	}
	ctx, cancel := h.opts.Context(r)
	defer cancel()
	code, err := run(ctx, wa)
	if err == nil {
		return
	}
	var invalid errInvalid
	switch {
	case errors.As(err, &invalid):
		httpapi.SendError(w, http.StatusBadRequest, invalid.Error())
	case errors.Is(err, whatsmeow.ErrInvalidImageFormat):
		h.opts.Fail(w, r, "invalid_image_format", err)
	case errors.Is(err, whatsmeow.ErrNoPushName):
		h.opts.Fail(w, r, "push_name_not_set", err)
	default:
		h.opts.Fail(w, r, code, err)
	}
}

// errInvalid é erro de entrada: vira 400 com o próprio texto.
type errInvalid string

func (e errInvalid) Error() string { return string(e) }

func (h *handlers) setStatus(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Status *string `json:"status"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	h.withWA(w, r, func(ctx context.Context, wa WA) (string, error) {
		text := ""
		if body.Status != nil {
			text = *body.Status
		}
		if err := wa.SetStatusMessage(ctx, types.SetStatusInput{Text: &text}); err != nil {
			return "set_status_failed", err
		}
		common.Success(w)
		return "", nil
	})
}

// setDisplayName grava o nome pelo app-state (setting pushName). O whatsmeow aplica o patch de volta e
// atualiza o PushName do device.
func (h *handlers) setDisplayName(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DisplayName *string `json:"displayName"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	h.withWA(w, r, func(ctx context.Context, wa WA) (string, error) {
		name := ""
		if body.DisplayName != nil {
			name = strings.TrimSpace(*body.DisplayName)
		}
		if name == "" {
			return "", errInvalid("displayName is required")
		}
		if err := wa.SendAppState(ctx, appstate.BuildSettingPushName(name)); err != nil {
			return "set_display_name_failed", err
		}
		common.OK(w, "result", true)
		return "", nil
	})
}

// setProfilePicture: JID vazio no SetGroupPhoto troca a foto da própria conta (sem atributo target, como o
// Baileys fazia para o próprio número). O WhatsApp só aceita JPEG.
func (h *handlers) setProfilePicture(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PictureMimetype string `json:"pictureMimetype"`
		PictureData     string `json:"pictureData"`
	}
	if !h.opts.Decode(w, r, &body) {
		return
	}
	h.withWA(w, r, func(ctx context.Context, wa WA) (string, error) {
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.PictureData))
		if err != nil || len(data) == 0 {
			return "", errInvalid("invalid pictureData")
		}
		if http.DetectContentType(data) != "image/jpeg" {
			return "", errInvalid("picture must be a JPEG image")
		}
		if _, err := wa.SetGroupPhoto(ctx, types.EmptyJID, data); err != nil {
			return "set_profile_picture_failed", err
		}
		common.OK(w, "result", true)
		return "", nil
	})
}

func (h *handlers) deleteProfilePicture(w http.ResponseWriter, r *http.Request) {
	h.withWA(w, r, func(ctx context.Context, wa WA) (string, error) {
		if _, err := wa.SetGroupPhoto(ctx, types.EmptyJID, nil); err != nil {
			return "delete_profile_picture_failed", err
		}
		common.OK(w, "result", true)
		return "", nil
	})
}

func (h *handlers) presence(state types.Presence) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.withWA(w, r, func(ctx context.Context, wa WA) (string, error) {
			if err := wa.SendPresence(ctx, state); err != nil {
				return "send_presence_failed", err
			}
			common.Success(w)
			return "", nil
		})
	}
}
