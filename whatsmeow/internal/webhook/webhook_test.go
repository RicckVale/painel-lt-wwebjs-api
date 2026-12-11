package webhook

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

type captured struct {
	method      string
	body        string
	apiKey      []string
	contentType string
}

type recorder struct {
	mu       sync.Mutex
	requests []captured
	status   int
	arrived  chan struct{}
}

func newRecorder(status int) *recorder {
	return &recorder{status: status, arrived: make(chan struct{}, 100)}
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	r.requests = append(r.requests, captured{
		method:      req.Method,
		body:        string(body),
		apiKey:      req.Header.Values("x-api-key"),
		contentType: req.Header.Get("Content-Type"),
	})
	r.mu.Unlock()
	w.WriteHeader(r.status)
	r.arrived <- struct{}{}
}

func (r *recorder) waitFor(t *testing.T, n int) []captured {
	t.Helper()
	for range n {
		select {
		case <-r.arrived:
		case <-time.After(3 * time.Second):
			t.Fatalf("webhook não chegou a tempo (esperados %d)", n)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]captured(nil), r.requests...)
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func newDispatcher(t *testing.T, opts Options) *Dispatcher {
	t.Helper()
	opts.Log = zerolog.Nop()
	d := New(opts)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		d.Close(ctx)
	})
	return d
}

func TestSendPostsEnvelopeWithAPIKey(t *testing.T) {
	rec := newRecorder(http.StatusOK)
	srv := httptest.NewServer(rec)
	defer srv.Close()

	d := newDispatcher(t, Options{Enabled: true, APIKey: "chave-do-crm"})
	d.Send(srv.URL, "minha-sessao", "qr", map[string]string{"qr": "2@AbC,xyz"})

	got := rec.waitFor(t, 1)[0]
	if got.method != http.MethodPost {
		t.Errorf("método = %s", got.method)
	}
	// Mesma ordem de chaves do Node: dataType, data, sessionId.
	want := `{"dataType":"qr","data":{"qr":"2@AbC,xyz"},"sessionId":"minha-sessao"}`
	if got.body != want {
		t.Errorf("corpo = %s\nesperado %s", got.body, want)
	}
	if len(got.apiKey) != 1 || got.apiKey[0] != "chave-do-crm" {
		t.Errorf("x-api-key = %v", got.apiKey)
	}
	if got.contentType != "application/json" {
		t.Errorf("Content-Type = %q", got.contentType)
	}
}

func TestSendOmitsDataWhenAbsent(t *testing.T) {
	rec := newRecorder(http.StatusOK)
	srv := httptest.NewServer(rec)
	defer srv.Close()

	d := newDispatcher(t, Options{Enabled: true, APIKey: "k"})
	d.Send(srv.URL, "s1", "ready", nil)

	got := rec.waitFor(t, 1)[0]
	if want := `{"dataType":"ready","sessionId":"s1"}`; got.body != want {
		t.Errorf("ready sem data: corpo = %s, esperado %s", got.body, want)
	}
}

func TestSendWithoutAPIKeyOmitsHeader(t *testing.T) {
	rec := newRecorder(http.StatusOK)
	srv := httptest.NewServer(rec)
	defer srv.Close()

	d := newDispatcher(t, Options{Enabled: true})
	d.Send(srv.URL, "s1", "ready", nil)

	got := rec.waitFor(t, 1)[0]
	if len(got.apiKey) != 0 {
		t.Errorf("sem API_KEY não deveria mandar x-api-key, veio %v", got.apiKey)
	}
}

func TestSendDoesNotRetryOnFailure(t *testing.T) {
	rec := newRecorder(http.StatusInternalServerError)
	srv := httptest.NewServer(rec)
	defer srv.Close()

	d := newDispatcher(t, Options{Enabled: true, APIKey: "k"})
	d.Send(srv.URL, "s1", "message", map[string]any{"message": map[string]any{"body": "oi"}})
	rec.waitFor(t, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	d.Close(ctx)
	if n := rec.count(); n != 1 {
		t.Errorf("falha não deve gerar retentativa (igual ao Node): %d requisições", n)
	}
}

func TestSendDisabledOrWithoutURLDoesNothing(t *testing.T) {
	rec := newRecorder(http.StatusOK)
	srv := httptest.NewServer(rec)
	defer srv.Close()

	off := newDispatcher(t, Options{Enabled: false, APIKey: "k"})
	off.Send(srv.URL, "s1", "ready", nil)

	on := newDispatcher(t, Options{Enabled: true, APIKey: "k"})
	on.Send("", "s1", "ready", nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	off.Close(ctx)
	on.Close(ctx)
	if n := rec.count(); n != 0 {
		t.Errorf("ENABLE_WEBHOOK=false ou URL vazia não deveria enviar: %d requisições", n)
	}
}

func TestSendDropsWhenQueueIsFull(t *testing.T) {
	release := make(chan struct{})
	var served atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		served.Add(1)
	}))
	defer srv.Close()

	d := newDispatcher(t, Options{Enabled: true, Workers: 1, QueueSize: 1})
	start := time.Now()
	for range 20 {
		d.Send(srv.URL, "s1", "message", nil)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Send não pode bloquear quem publica: levou %v", elapsed)
	}
	close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	d.Close(ctx)
	if n := served.Load(); n < 1 || n > 3 {
		t.Errorf("com 1 worker e fila de 1, esperava entregar de 1 a 3 e descartar o resto; entregou %d", n)
	}
}

func TestEncodeKeepsContractShape(t *testing.T) {
	body, err := Encode("s1", "disconnected", map[string]string{"reason": "LOGOUT"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"dataType":"disconnected","data":{"reason":"LOGOUT"},"sessionId":"s1"}`; string(body) != want {
		t.Errorf("Encode = %s", body)
	}
}
