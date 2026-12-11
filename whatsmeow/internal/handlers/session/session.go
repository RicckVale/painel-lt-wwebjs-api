// Package session espelha src/controllers/sessionController.js: as rotas /session/*.
// Os textos e status HTTP são os do contrato (docs/tecnicos/whatsmeow-contrato.md, seção 1.1).
package session

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/rs/zerolog"
	qrcode "github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	core "floume/wwebjs-whatsmeow/internal/session"
)

// Service é o que os handlers precisam do gerenciador de sessões (session.Manager).
type Service interface {
	Start(ctx context.Context, sessionID string) (core.StartOutcome, error)
	Stop(sessionID string) error
	Restart(ctx context.Context, sessionID string) error
	Terminate(ctx context.Context, sessionID string) (existed bool, err error)
	Flush(ctx context.Context, onlyInactive bool) error
	Validate(sessionID string) core.Validation
	QR(sessionID string) (qr string, exists bool)
	RequestPairingCode(ctx context.Context, sessionID, phone string, showNotification bool) (string, error)
	IDs() []string
}

type messageResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type qrResponse struct {
	Success bool   `json:"success"`
	QR      string `json:"qr"`
}

type pairingResponse struct {
	Success     bool   `json:"success"`
	Result      string `json:"result"`
	PairingCode string `json:"pairingCode"`
}

type sessionsResponse struct {
	Success bool     `json:"success"`
	Result  []string `json:"result"`
}

const qrNotReady = "qr code not ready or already scanned"

type handlers struct {
	svc       Service
	log       zerolog.Logger
	bodyLimit int64
}

// Routes devolve as rotas de sessão usando o Manager do serviço.
func Routes(deps httpapi.Deps) []httpapi.Route {
	return RoutesFor(deps.Sessions, deps.Log, httpapi.BodyLimit(deps.Config))
}

// RoutesFor monta as rotas sobre qualquer Service (usado nos testes).
func RoutesFor(svc Service, log zerolog.Logger, bodyLimit int64) []httpapi.Route {
	h := &handlers{svc: svc, log: log, bodyLimit: bodyLimit}
	get, post := http.MethodGet, http.MethodPost
	named := httpapi.SessionName
	return []httpapi.Route{
		{Method: get, Path: "/session/getSessions", Handler: h.getSessions},
		{Method: get, Path: "/session/start/{sessionId}", Handler: h.start, Session: named},
		{Method: get, Path: "/session/stop/{sessionId}", Handler: h.stop, Session: named},
		{Method: get, Path: "/session/status/{sessionId}", Handler: h.status, Session: named},
		{Method: get, Path: "/session/qr/{sessionId}", Handler: h.qr, Session: named},
		{Method: get, Path: "/session/qr/{sessionId}/image", Handler: h.qrImage, Session: named},
		{Method: post, Path: "/session/requestPairingCode/{sessionId}", Handler: h.requestPairingCode, Session: named},
		{Method: get, Path: "/session/restart/{sessionId}", Handler: h.restart, Session: named},
		{Method: get, Path: "/session/terminate/{sessionId}", Handler: h.terminate, Session: named},
		{Method: get, Path: "/session/terminateInactive", Handler: h.terminateInactive},
		{Method: get, Path: "/session/terminateAll", Handler: h.terminateAll},
		{Method: get, Path: "/session/getPageScreenshot/{sessionId}", Handler: h.getPageScreenshot, Session: named},
	}
}

func ok(w http.ResponseWriter, status int, message string) {
	httpapi.WriteJSON(w, status, messageResponse{Success: true, Message: message})
}

func notOK(w http.ResponseWriter, message string) {
	httpapi.WriteJSON(w, http.StatusOK, messageResponse{Success: false, Message: message})
}

func (h *handlers) start(w http.ResponseWriter, r *http.Request) {
	sessionID := httpapi.SessionID(r)
	outcome, err := h.svc.Start(r.Context(), sessionID)
	if err != nil {
		// O detalhe (banco, credencial) fica só no log.
		h.log.Error().Err(err).Str("sessionId", sessionID).Msg("Failed to start session")
		httpapi.SendError(w, http.StatusUnprocessableEntity, "session_start_failed")
		return
	}
	switch outcome {
	case core.StartAlreadyConnected:
		ok(w, http.StatusOK, "session_already_connected")
	case core.StartInProgress:
		// Subindo ou aguardando QR: o CRM segue consultando status e QR.
		ok(w, http.StatusAccepted, "session_initialization_in_progress")
	default:
		ok(w, http.StatusAccepted, "session_initialization_started")
	}
}

func (h *handlers) stop(w http.ResponseWriter, r *http.Request) {
	sessionID := httpapi.SessionID(r)
	if err := h.svc.Stop(sessionID); err != nil {
		h.log.Error().Err(err).Str("sessionId", sessionID).Msg("Failed to stop session")
		httpapi.SendError(w, http.StatusInternalServerError, "session_stop_failed")
		return
	}
	ok(w, http.StatusOK, "Session stopped successfully")
}

func (h *handlers) status(w http.ResponseWriter, r *http.Request) {
	httpapi.WriteJSON(w, http.StatusOK, h.svc.Validate(httpapi.SessionID(r)))
}

// currentQR responde os casos sem QR e devolve o código quando existe.
func (h *handlers) currentQR(w http.ResponseWriter, r *http.Request) (string, bool) {
	qr, exists := h.svc.QR(httpapi.SessionID(r))
	if !exists {
		notOK(w, core.MsgSessionNotFound)
		return "", false
	}
	if qr == "" {
		notOK(w, qrNotReady)
		return "", false
	}
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Expires", "0")
	return qr, true
}

func (h *handlers) qr(w http.ResponseWriter, r *http.Request) {
	if qr, found := h.currentQR(w, r); found {
		httpapi.WriteJSON(w, http.StatusOK, qrResponse{Success: true, QR: qr})
	}
}

func (h *handlers) qrImage(w http.ResponseWriter, r *http.Request) {
	qr, found := h.currentQR(w, r)
	if !found {
		return
	}
	code, err := qrcode.New(qr, qrcode.Medium)
	if err != nil {
		h.log.Error().Err(err).Str("sessionId", httpapi.SessionID(r)).Msg("Failed to get session qr code image")
		httpapi.SendError(w, http.StatusInternalServerError, "qr_image_failed")
		return
	}
	// Tamanho negativo = pixels por módulo; 5 px e margem de 4 módulos são os padrões do qr-image do Node.
	png, err := code.PNG(-5)
	if err != nil {
		h.log.Error().Err(err).Str("sessionId", httpapi.SessionID(r)).Msg("Failed to get session qr code image")
		httpapi.SendError(w, http.StatusInternalServerError, "qr_image_failed")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(png)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

// phoneNumber aceita string ou número no JSON, como o String(phoneNumber) do Node.
type phoneNumber string

func (p *phoneNumber) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		*p = phoneNumber(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		*p = phoneNumber(number.String())
		return nil
	}
	*p = ""
	return nil
}

func hasDigit(s string) bool {
	return strings.ContainsAny(s, "0123456789")
}

func (h *handlers) requestPairingCode(w http.ResponseWriter, r *http.Request) {
	sessionID := httpapi.SessionID(r)
	var body struct {
		PhoneNumber      phoneNumber `json:"phoneNumber"`
		ShowNotification *bool       `json:"showNotification"`
	}
	if err := httpapi.DecodeJSON(w, r, h.bodyLimit, &body); err != nil {
		httpapi.SendError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !hasDigit(string(body.PhoneNumber)) {
		httpapi.SendError(w, http.StatusBadRequest, core.ErrPhoneRequired.Error())
		return
	}
	showNotification := body.ShowNotification == nil || *body.ShowNotification
	code, err := h.svc.RequestPairingCode(r.Context(), sessionID, string(body.PhoneNumber), showNotification)
	switch {
	case err == nil:
		httpapi.WriteJSON(w, http.StatusOK, pairingResponse{Success: true, Result: code, PairingCode: code})
	case errors.Is(err, core.ErrPhoneRequired):
		httpapi.SendError(w, http.StatusBadRequest, core.ErrPhoneRequired.Error())
	case errors.Is(err, core.ErrSessionNotFound):
		notOK(w, core.MsgSessionNotFound)
	case errors.Is(err, core.ErrAlreadyPaired), errors.Is(err, core.ErrNotReady),
		errors.Is(err, whatsmeow.ErrPhoneNumberTooShort), errors.Is(err, whatsmeow.ErrPhoneNumberIsNotInternational):
		httpapi.SendError(w, http.StatusInternalServerError, err.Error())
	default:
		h.log.Error().Err(err).Str("sessionId", sessionID).Msg("Failed to request pairing code")
		httpapi.SendError(w, http.StatusInternalServerError, "pairing_code_request_failed")
	}
}

func (h *handlers) restart(w http.ResponseWriter, r *http.Request) {
	sessionID := httpapi.SessionID(r)
	if validation := h.svc.Validate(sessionID); validation.Message == core.MsgSessionNotFound {
		httpapi.WriteJSON(w, http.StatusOK, validation)
		return
	}
	if err := h.svc.Restart(r.Context(), sessionID); err != nil {
		h.log.Error().Err(err).Str("sessionId", sessionID).Msg("Failed to restart session")
		httpapi.SendError(w, http.StatusInternalServerError, "session_restart_failed")
		return
	}
	ok(w, http.StatusOK, "Restarted successfully")
}

func (h *handlers) terminate(w http.ResponseWriter, r *http.Request) {
	sessionID := httpapi.SessionID(r)
	existed, err := h.svc.Terminate(r.Context(), sessionID)
	if err != nil {
		h.log.Error().Err(err).Str("sessionId", sessionID).Msg("Failed to terminate session")
		httpapi.SendError(w, http.StatusInternalServerError, "session_terminate_failed")
		return
	}
	if !existed {
		// Sem sessão em memória a credencial ainda podia estar no banco: o próximo start reconectaria sem QR.
		ok(w, http.StatusOK, "session_not_found_auth_removed")
		return
	}
	ok(w, http.StatusOK, "Logged out successfully")
}

func (h *handlers) flush(w http.ResponseWriter, r *http.Request, onlyInactive bool) {
	if err := h.svc.Flush(r.Context(), onlyInactive); err != nil {
		h.log.Error().Err(err).Bool("onlyInactive", onlyInactive).Msg("Failed to terminate sessions")
		httpapi.SendError(w, http.StatusInternalServerError, "session_flush_failed")
		return
	}
	ok(w, http.StatusOK, "Flush completed successfully")
}

func (h *handlers) terminateInactive(w http.ResponseWriter, r *http.Request) { h.flush(w, r, true) }

func (h *handlers) terminateAll(w http.ResponseWriter, r *http.Request) { h.flush(w, r, false) }

func (h *handlers) getSessions(w http.ResponseWriter, r *http.Request) {
	ids := h.svc.IDs()
	if ids == nil {
		ids = []string{}
	}
	httpapi.WriteJSON(w, http.StatusOK, sessionsResponse{Success: true, Result: ids})
}

// getPageScreenshot: não há navegador; segue 501 como no motor atual.
func (h *handlers) getPageScreenshot(w http.ResponseWriter, r *http.Request) {
	httpapi.SendNotSupported(w)
}
