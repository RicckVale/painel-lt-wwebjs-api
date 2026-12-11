// Package health espelha src/controllers/healthController.js: /ping e o callback local de exemplo.
package health

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	qrcode "github.com/skip2/go-qrcode"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

type pingResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type successResponse struct {
	Success bool `json:"success"`
}

// Routes devolve as rotas de health. /localCallbackExample só existe com ENABLE_LOCAL_CALLBACK_EXAMPLE=true.
func Routes(deps httpapi.Deps) []httpapi.Route {
	routes := []httpapi.Route{
		{Method: http.MethodGet, Path: "/ping", Handler: ping, Public: true},
	}
	if deps.Config.EnableLocalCallbackExample {
		routes = append(routes, httpapi.Route{
			Method: http.MethodPost, Path: "/localCallbackExample", Handler: localCallbackExample(deps), RateLimit: true,
		})
	}
	return routes
}

func ping(w http.ResponseWriter, r *http.Request) {
	httpapi.WriteJSON(w, http.StatusOK, pingResponse{Success: true, Message: "pong"})
}

// localCallbackExample é só para desenvolvimento: mostra o QR no terminal e grava o corpo recebido
// em <SESSIONS_PATH>/message_log.txt.
func localCallbackExample(deps httpapi.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, httpapi.BodyLimit(deps.Config)))
		if err != nil {
			httpapi.SendError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		var body struct {
			DataType string `json:"dataType"`
			Data     struct {
				QR string `json:"qr"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			httpapi.SendError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if body.DataType == "qr" && body.Data.QR != "" {
			if code, err := qrcode.New(body.Data.QR, qrcode.Medium); err == nil {
				fmt.Println(code.ToSmallString(false))
			}
		}
		if err := appendLog(deps.Config.SessionsPath, raw); err != nil {
			deps.Log.Error().Err(err).Msg("Failed to handle local callback")
			httpapi.SendError(w, http.StatusInternalServerError, "failed to write callback log")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, successResponse{Success: true})
	}
}

func appendLog(sessionsPath string, raw []byte) error {
	if err := os.MkdirAll(sessionsPath, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(sessionsPath, "message_log.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(raw, '\r', '\n'))
	return err
}
