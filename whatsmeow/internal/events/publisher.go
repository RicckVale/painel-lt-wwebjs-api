package events

// WebhookSender entrega o evento por HTTP (internal/webhook.Dispatcher).
type WebhookSender interface {
	Send(url, sessionID, dataType string, data any)
}

// Broadcaster entrega o evento por WebSocket (internal/ws.Hub).
type Broadcaster interface {
	Broadcast(sessionID, dataType string, data any)
}

// Publisher publica um evento da sessão no webhook e no WebSocket, respeitando DISABLED_CALLBACKS.
// É o equivalente ao par triggerWebhook + triggerWebSocket do initializeEvents (src/sessions.js).
type Publisher struct {
	webhook  WebhookSender
	ws       Broadcaster
	urlFor   func(sessionID string) string
	disabled map[string]struct{}
}

// NewPublisher monta o Publisher. urlFor resolve o webhook da sessão (override por sessão ou URL base).
func NewPublisher(webhook WebhookSender, ws Broadcaster, urlFor func(string) string, disabledCallbacks []string) *Publisher {
	disabled := make(map[string]struct{}, len(disabledCallbacks))
	for _, name := range disabledCallbacks {
		disabled[name] = struct{}{}
	}
	return &Publisher{webhook: webhook, ws: ws, urlFor: urlFor, disabled: disabled}
}

// Enabled diz se o dataType não está em DISABLED_CALLBACKS.
func (p *Publisher) Enabled(dataType string) bool {
	_, off := p.disabled[dataType]
	return !off
}

// Publish envia {dataType, data, sessionId}. data nil sai sem a chave "data" (ready, authenticated).
func (p *Publisher) Publish(sessionID, dataType string, data any) {
	if p == nil || !p.Enabled(dataType) {
		return
	}
	if p.webhook != nil {
		p.webhook.Send(p.urlFor(sessionID), sessionID, dataType, data)
	}
	if p.ws != nil {
		p.ws.Broadcast(sessionID, dataType, data)
	}
}
