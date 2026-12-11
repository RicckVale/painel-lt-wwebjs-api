// Package common tem o que os handlers de conversa, contato, grupo e canal repetem: leitura do corpo,
// respostas no formato do contrato e o mapeamento dos erros do chatstore.
package common

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// Options é o que todo grupo de handlers recebe.
type Options struct {
	Log       zerolog.Logger
	BodyLimit int64
	// QueryTimeout limita cada chamada ao WhatsApp (BAILEYS_DEFAULT_QUERY_TIMEOUT_MS).
	QueryTimeout time.Duration
}

// OptionsFrom monta as Options a partir da configuração do serviço.
func OptionsFrom(cfg *config.Config, log zerolog.Logger) Options {
	return Options{Log: log, BodyLimit: httpapi.BodyLimit(cfg), QueryTimeout: cfg.DefaultQueryTimeout}
}

// Context devolve o contexto da requisição com o teto de tempo das consultas ao WhatsApp.
func (o Options) Context(r *http.Request) (context.Context, context.CancelFunc) {
	if o.QueryTimeout <= 0 {
		return context.WithCancel(r.Context())
	}
	return context.WithTimeout(r.Context(), o.QueryTimeout)
}

// Decode lê o corpo JSON em dst. Em caso de erro já responde (400 ou 413) e devolve false.
func (o Options) Decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	err := httpapi.DecodeJSON(w, r, o.BodyLimit, dst)
	switch {
	case err == nil:
		return true
	case errors.Is(err, httpapi.ErrBodyTooLarge):
		httpapi.SendError(w, http.StatusRequestEntityTooLarge, httpapi.ErrBodyTooLarge.Error())
	default:
		httpapi.SendError(w, http.StatusBadRequest, "invalid request body")
	}
	return false
}

// Fail registra o erro interno e responde 500 com um código curto: o detalhe fica só no log.
func (o Options) Fail(w http.ResponseWriter, r *http.Request, code string, err error) {
	o.Log.Error().Err(err).Str("sessionId", httpapi.SessionID(r)).Str("route", r.URL.Path).Msg(code)
	httpapi.SendError(w, http.StatusInternalServerError, code)
}

// StoreError responde aos erros conhecidos do chatstore e devolve true; erro desconhecido devolve false.
// notFoundStatus é o status de "conversa não encontrada": 404 nas rotas /chat e 500 nas /client, como no Node.
func StoreError(w http.ResponseWriter, err error, notFoundStatus int, notFoundMessage string) bool {
	switch {
	case errors.Is(err, chatstore.ErrSessionNotFound):
		httpapi.SendError(w, http.StatusNotFound, chatstore.ErrSessionNotFound.Error())
	case errors.Is(err, chatstore.ErrNotSupported):
		httpapi.SendNotSupported(w)
	case errors.Is(err, chatstore.ErrChatNotFound):
		httpapi.SendError(w, notFoundStatus, notFoundMessage)
	default:
		return false
	}
	return true
}

// OK responde {success:true, <field>: value}.
func OK(w http.ResponseWriter, field string, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		httpapi.SendError(w, http.StatusInternalServerError, "response_encoding_failed")
		return
	}
	name, _ := json.Marshal(field)
	var body bytes.Buffer
	body.WriteString(`{"success":true,`)
	body.Write(name)
	body.WriteByte(':')
	body.Write(encoded)
	body.WriteString("}\n")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
}

// Success responde {success:true}.
func Success(w http.ResponseWriter) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]bool{"success": true})
}

// NotSupported é o handler das rotas sem equivalente no whatsmeow: 501 not_supported_by_baileys.
func NotSupported(w http.ResponseWriter, _ *http.Request) {
	httpapi.SendNotSupported(w)
}

// Text aceita string ou número no JSON (o CRM manda chatId e number das duas formas).
type Text string

func (t *Text) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*t = ""
		return nil
	}
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*t = Text(strings.TrimSpace(s))
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return errors.New("esperado texto ou número")
	}
	*t = Text(n.String())
	return nil
}

// Int aceita número ou texto numérico no JSON. Valor ausente fica com Set=false.
type Int struct {
	Value int64
	Set   bool
}

func (i *Int) UnmarshalJSON(data []byte) error {
	trimmed := strings.Trim(strings.TrimSpace(string(data)), `"`)
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	f, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || f != f || f > 1e15 || f < -1e15 {
		return errors.New("esperado número")
	}
	i.Value, i.Set = int64(f), true
	return nil
}

// Ptr devolve o valor como ponteiro, ou nil quando ausente.
func (i Int) Ptr() *int64 {
	if !i.Set {
		return nil
	}
	return &i.Value
}

// Texts aceita uma lista de ids ou um id só.
type Texts []string

func (t *Texts) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var list []Text
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return err
		}
		for _, item := range list {
			*t = append(*t, string(item))
		}
		return nil
	}
	var one Text
	if err := json.Unmarshal(trimmed, &one); err != nil {
		return err
	}
	*t = append(*t, string(one))
	return nil
}
