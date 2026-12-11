// Package server monta o servidor HTTP: registro de rotas (registry.go), middlewares iguais aos de
// src/middleware.js e o upgrade de WebSocket em {BASE_PATH}/ws/{sessionId}.
package server

import (
	"net/http"
	"strings"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/ws"
)

// New monta o handler HTTP do serviço com os módulos informados (em produção, server.Modules).
func New(deps httpapi.Deps, hub *ws.Hub, modules []httpapi.Module) http.Handler {
	cfg := deps.Config
	mux := http.NewServeMux()
	prefix := strings.TrimSuffix(cfg.BasePath, "/")

	requireKey := apiKey(cfg.APIKey)
	limiter := newRateLimiter(cfg.RateLimitMax, cfg.RateLimitWindow, cfg.TrustProxy)
	requireConnected := sessionConnected(deps.Sessions.Validate)

	for _, module := range modules {
		for _, route := range module(deps) {
			mux.Handle(route.Method+" "+prefix+route.Path, wrap(route, requireKey, limiter.middleware, requireConnected))
		}
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpapi.SendError(w, http.StatusNotFound, "Not Found")
	})

	withCORS := cors(cfg.AllowedOrigins)(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isWebSocketUpgrade(r) {
			if sessionID, ok := ws.SessionFromPath(cfg.BasePath, r.URL.Path); ok && hub != nil {
				hub.ServeSession(w, r, sessionID)
				return
			}
			http.NotFound(w, r)
			return
		}
		withCORS.ServeHTTP(w, r)
	})
}

// wrap aplica os middlewares na mesma ordem do Node: apikey, rate limit, nome da sessão, sessão conectada.
func wrap(route httpapi.Route, requireKey, rateLimit, requireConnected middleware) http.Handler {
	var handler http.Handler = route.Handler
	switch route.Session {
	case httpapi.SessionConnected:
		handler = sessionName(requireConnected(handler))
	case httpapi.SessionName:
		handler = sessionName(handler)
	}
	if route.RateLimit {
		handler = rateLimit(handler)
	}
	if !route.Public {
		handler = requireKey(handler)
	}
	return handler
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}
