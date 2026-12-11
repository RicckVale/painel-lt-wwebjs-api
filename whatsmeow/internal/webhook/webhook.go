// Package webhook entrega os eventos ao CRM por HTTP, no mesmo formato do triggerWebhook de src/utils.js:
// POST com corpo {"dataType","data","sessionId"} e header x-api-key. Como no Node, não há assinatura
// nem retentativa: falha só vira log.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// Envelope é o corpo do webhook e também a mensagem do WebSocket.
// A ordem dos campos é a do Node ({ dataType, data, sessionId }); data some do JSON quando não existe.
type Envelope struct {
	DataType  string `json:"dataType"`
	Data      any    `json:"data,omitempty"`
	SessionID string `json:"sessionId"`
}

// Encode serializa o envelope. data nil não gera a chave "data" (igual ao undefined do JavaScript).
func Encode(sessionID, dataType string, data any) ([]byte, error) {
	return json.Marshal(Envelope{DataType: dataType, Data: data, SessionID: sessionID})
}

// Options configura o Dispatcher.
type Options struct {
	Enabled bool   // ENABLE_WEBHOOK
	APIKey  string // API_KEY, enviada em x-api-key
	Client  *http.Client
	// Workers é o número de entregas simultâneas; QueueSize limita a fila (evento a mais é descartado com log).
	Workers   int
	QueueSize int
	Log       zerolog.Logger
}

const (
	defaultWorkers   = 16
	defaultQueueSize = 2000
	// O axios do Node não tem timeout; aqui há um teto para um CRM travado não prender os workers.
	defaultTimeout = 30 * time.Second
)

type job struct {
	url       string
	sessionID string
	dataType  string
	body      []byte
}

// Dispatcher envia webhooks em segundo plano, sem bloquear quem publica o evento.
type Dispatcher struct {
	enabled bool
	apiKey  string
	client  *http.Client
	log     zerolog.Logger

	queue chan job
	wg    sync.WaitGroup

	mu     sync.RWMutex
	closed bool
}

// New cria o Dispatcher e sobe os workers.
func New(opts Options) *Dispatcher {
	if opts.Workers <= 0 {
		opts.Workers = defaultWorkers
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = defaultQueueSize
	}
	if opts.Client == nil {
		opts.Client = &http.Client{Timeout: defaultTimeout}
	}
	d := &Dispatcher{
		enabled: opts.Enabled,
		apiKey:  opts.APIKey,
		client:  opts.Client,
		log:     opts.Log,
		queue:   make(chan job, opts.QueueSize),
	}
	for range opts.Workers {
		d.wg.Add(1)
		go d.worker()
	}
	return d
}

// Send enfileira o webhook. O corpo é serializado na hora, então mudanças posteriores em data não vazam.
func (d *Dispatcher) Send(url, sessionID, dataType string, data any) {
	if !d.enabled {
		return
	}
	if url == "" {
		d.log.Error().Str("sessionId", sessionID).Str("dataType", dataType).Msg("Webhook sem URL configurada")
		return
	}
	body, err := Encode(sessionID, dataType, data)
	if err != nil {
		d.log.Error().Err(err).Str("sessionId", sessionID).Str("dataType", dataType).Msg("Falha ao serializar webhook")
		return
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return
	}
	select {
	case d.queue <- job{url: url, sessionID: sessionID, dataType: dataType, body: body}:
	default:
		d.log.Error().Str("sessionId", sessionID).Str("dataType", dataType).Msg("Fila de webhooks cheia: evento descartado")
	}
}

// Close para de aceitar eventos e espera a fila esvaziar (ou o contexto acabar).
func (d *Dispatcher) Close(ctx context.Context) {
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		close(d.queue)
	}
	d.mu.Unlock()
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (d *Dispatcher) worker() {
	defer d.wg.Done()
	for j := range d.queue {
		d.deliver(j)
	}
}

func (d *Dispatcher) deliver(j job) {
	req, err := http.NewRequest(http.MethodPost, j.url, bytes.NewReader(j.body))
	if err != nil {
		d.log.Error().Err(err).Str("sessionId", j.sessionID).Str("dataType", j.dataType).Msg("Failed to send webhook message")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if d.apiKey != "" {
		// Atribuição direta para o nome sair em minúsculas, como o axios envia.
		req.Header["x-api-key"] = []string{d.apiKey}
	}
	resp, err := d.client.Do(req)
	if err != nil {
		d.log.Error().Err(err).Str("sessionId", j.sessionID).Str("dataType", j.dataType).Msg("Failed to send webhook message")
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		d.log.Error().Int("status", resp.StatusCode).Str("sessionId", j.sessionID).Str("dataType", j.dataType).Msg("Failed to send webhook message")
		return
	}
	d.log.Debug().Str("sessionId", j.sessionID).Str("dataType", j.dataType).Msg("Webhook message sent")
}
