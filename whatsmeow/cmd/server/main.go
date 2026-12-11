// Comando server sobe o serviço WhatsApp do Floume sobre o whatsmeow, com a mesma API HTTP,
// os mesmos webhooks e o mesmo WebSocket do wwebjs em Node (docs/tecnicos/whatsmeow-contrato.md).
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	waLog "go.mau.fi/whatsmeow/util/log"

	"floume/wwebjs-whatsmeow/internal/config"
	"floume/wwebjs-whatsmeow/internal/events"
	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/server"
	"floume/wwebjs-whatsmeow/internal/session"
	"floume/wwebjs-whatsmeow/internal/store"
	"floume/wwebjs-whatsmeow/internal/webhook"
	"floume/wwebjs-whatsmeow/internal/ws"
)

const shutdownTimeout = 20 * time.Second

func main() {
	os.Exit(run())
}

func run() int {
	bootLog := zerolog.New(os.Stdout).With().Timestamp().Logger()

	cfg, err := config.Load()
	if err != nil {
		bootLog.Error().Err(err).Msg("Falha ao carregar a configuração")
		return 1
	}
	level, err := zerolog.ParseLevel(cfg.LogLevel)
	if err != nil {
		level = zerolog.InfoLevel
	}
	log := bootLog.Level(level)

	if err := cfg.Validate(); err != nil {
		log.Error().Msg(err.Error() + ". Exiting...")
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DatabasePath(), waLog.Zerolog(log.Level(zerolog.WarnLevel)))
	if err != nil {
		log.Error().Err(err).Msg("Falha ao abrir o banco das sessões")
		return 1
	}
	defer st.Close()

	dispatcher := webhook.New(webhook.Options{Enabled: cfg.EnableWebhook, APIKey: cfg.APIKey, Log: log})
	hub := ws.NewHub(cfg.EnableWebSocket, log)
	publisher := events.NewPublisher(dispatcher, hub, cfg.WebhookURLFor, cfg.DisabledCallbacks)
	manager := session.NewManager(session.Options{Config: cfg, Store: st, Publisher: publisher, Hub: hub, Log: log})

	deps := httpapi.Deps{Config: cfg, Sessions: manager, Log: log}
	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           server.New(deps, hub, server.Modules),
		ReadHeaderTimeout: 15 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- httpServer.ListenAndServe() }()
	log.Info().Msg("Server running on port " + cfg.Port)

	manager.StartWatchdog()
	if cfg.AutoStartSessions {
		log.Info().Msg("Starting all sessions")
		manager.Restore(ctx)
	}

	exitCode := 0
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error().Err(err).Msg("Servidor HTTP parou")
			exitCode = 1
		}
	case <-ctx.Done():
		log.Info().Msg("Encerramento: fechando servidor e sessões WhatsApp")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	// Sessões param sem logout: a credencial fica no banco e volta no próximo boot.
	manager.Shutdown()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Error().Err(err).Msg("Timeout no encerramento do servidor")
		exitCode = 1
	}
	dispatcher.Close(shutdownCtx)
	return exitCode
}
