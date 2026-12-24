// Package config lê a configuração do serviço das variáveis de ambiente.
//
// Os nomes são os mesmos do src/config.js (Node), para o .env de produção não mudar no cutover.
// As variáveis BAILEYS_* continuam com esse nome até o cutover (decisão em docs/tecnicos/whatsmeow-contrato.md).
package config

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config é a configuração resolvida do serviço.
type Config struct {
	Port         string
	SessionsPath string
	APIKey       string

	BaseWebhookURL    string
	EnableWebhook     bool
	EnableWebSocket   bool
	DisabledCallbacks []string

	BasePath       string
	TrustProxy     bool
	AllowedOrigins []string

	RateLimitMax    int
	RateLimitWindow time.Duration

	LogLevel                   string
	MaxAttachmentSize          int64
	SetMessagesAsSeen          bool
	MarkOnlineOnConnect        bool
	AutoStartSessions          bool
	EnableSwaggerEndpoint      bool
	EnableLocalCallbackExample bool

	// Mensagem do histórico só vira webhook "message" se tiver até N segundos (0 = nunca; -1 = sem limite).
	HistoryWebhookMaxAgeSeconds int
	HistoryReadyDebounce        time.Duration
	HistoryOnDemandTimeout      time.Duration
	StoreMaxMessagesPerChat     int
	StorePersistMessagesPerChat int
	// Regra gravada: sem pareamento não se pede full history. No Go o padrão é false.
	SyncFullHistory bool

	KeepAliveInterval   time.Duration
	ConnectTimeout      time.Duration
	DefaultQueryTimeout time.Duration
	ProbeInterval       time.Duration
	ProbeTimeout        time.Duration
	ProbeMaxFailures    int
	InboundSilence      time.Duration

	getenv func(string) string
}

// FromEnv monta a Config a partir de uma função de leitura de ambiente (os.Getenv em produção).
func FromEnv(getenv func(string) string) *Config {
	c := &Config{getenv: getenv}

	c.Port = orDefault(getenv("PORT"), "3000")
	c.SessionsPath = orDefault(getenv("SESSIONS_PATH"), "./sessions")
	c.APIKey = getenv("API_KEY")

	c.BaseWebhookURL = getenv("BASE_WEBHOOK_URL")
	c.EnableWebhook = boolDefault(getenv("ENABLE_WEBHOOK"), true)
	c.EnableWebSocket = boolDefault(getenv("ENABLE_WEBSOCKET"), false)
	if v := getenv("DISABLED_CALLBACKS"); v != "" {
		c.DisabledCallbacks = strings.Split(v, "|")
	}

	c.BasePath = orDefault(getenv("BASE_PATH"), "/")
	c.TrustProxy = boolDefault(getenv("TRUST_PROXY"), false)
	if v := getenv("ALLOWED_ORIGINS"); v != "" {
		c.AllowedOrigins = strings.Split(v, ",")
	}

	c.RateLimitMax = intOr(getenv("RATE_LIMIT_MAX"), 1000)
	c.RateLimitWindow = time.Duration(intOr(getenv("RATE_LIMIT_WINDOW_MS"), 1000)) * time.Millisecond

	c.LogLevel = orDefault(getenv("LOG_LEVEL"), "info")
	c.MaxAttachmentSize = int64(intOr(getenv("MAX_ATTACHMENT_SIZE"), 10000000))
	c.SetMessagesAsSeen = strings.EqualFold(getenv("SET_MESSAGES_AS_SEEN"), "true")
	c.MarkOnlineOnConnect = boolDefault(getenv("MARK_ONLINE_ON_CONNECT"), false)
	c.AutoStartSessions = boolDefault(getenv("AUTO_START_SESSIONS"), true)
	c.EnableSwaggerEndpoint = strings.EqualFold(getenv("ENABLE_SWAGGER_ENDPOINT"), "true")
	c.EnableLocalCallbackExample = strings.EqualFold(getenv("ENABLE_LOCAL_CALLBACK_EXAMPLE"), "true")

	c.HistoryWebhookMaxAgeSeconds = intDefault(getenv("BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS"), 900)
	c.HistoryReadyDebounce = msMin(getenv("BAILEYS_HISTORY_READY_DEBOUNCE_MS"), 5000, 0)
	c.HistoryOnDemandTimeout = msMin(getenv("BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS"), 15000, 0)
	c.StoreMaxMessagesPerChat = max(50, intDefault(getenv("BAILEYS_STORE_MAX_MESSAGES_PER_CHAT"), 500))
	c.StorePersistMessagesPerChat = max(20, intDefault(getenv("BAILEYS_STORE_PERSIST_MESSAGES_PER_CHAT"), 200))
	c.SyncFullHistory = boolDefault(getenv("BAILEYS_SYNC_FULL_HISTORY"), false)

	c.KeepAliveInterval = msMin(getenv("BAILEYS_KEEP_ALIVE_INTERVAL_MS"), 30000, 5000)
	c.ConnectTimeout = msMin(getenv("BAILEYS_CONNECT_TIMEOUT_MS"), 60000, 5000)
	c.DefaultQueryTimeout = msMin(getenv("BAILEYS_DEFAULT_QUERY_TIMEOUT_MS"), 60000, 5000)
	c.ProbeInterval = msMin(getenv("BAILEYS_PROBE_INTERVAL_MS"), 90000, 0)
	c.ProbeTimeout = msMin(getenv("BAILEYS_PROBE_TIMEOUT_MS"), 20000, 1000)
	c.ProbeMaxFailures = max(1, intDefault(getenv("BAILEYS_PROBE_MAX_FAILURES"), 2))
	c.InboundSilence = msMin(getenv("BAILEYS_INBOUND_SILENCE_MS"), 2*60*60*1000, 0)

	return c
}

// Validate replica a checagem do server.js: webhook ligado exige BASE_WEBHOOK_URL.
func (c *Config) Validate() error {
	if c.EnableWebhook && c.BaseWebhookURL == "" {
		return errors.New("BASE_WEBHOOK_URL environment variable is not set")
	}
	return nil
}

// WebhookURLFor devolve o webhook da sessão: <SESSIONID em maiúsculas>_WEBHOOK_URL, senão BASE_WEBHOOK_URL.
func (c *Config) WebhookURLFor(sessionID string) string {
	if c.getenv != nil {
		if v := c.getenv(strings.ToUpper(sessionID) + "_WEBHOOK_URL"); v != "" {
			return v
		}
	}
	return c.BaseWebhookURL
}

// DatabasePath é o arquivo SQLite único do serviço (sqlstore do whatsmeow + tabelas próprias).
func (c *Config) DatabasePath() string {
	return filepath.Join(c.SessionsPath, "whatsmeow.db")
}

// IsEventEnabled diz se o dataType não está em DISABLED_CALLBACKS.
func (c *Config) IsEventEnabled(dataType string) bool {
	for _, d := range c.DisabledCallbacks {
		if d == dataType {
			return false
		}
	}
	return true
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// boolDefault: vazio usa o padrão; qualquer outro valor só é true se for "true" (sem diferenciar maiúsculas).
func boolDefault(v string, def bool) bool {
	if v == "" {
		return def
	}
	return strings.EqualFold(v, "true")
}

// parseIntPrefix imita o parseInt do JavaScript: aceita espaços, sinal e o prefixo numérico ("10abc" → 10).
func parseIntPrefix(v string) (int, bool) {
	s := strings.TrimSpace(v)
	end := 0
	if end < len(s) && (s[end] == '+' || s[end] == '-') {
		end++
	}
	digits := end
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == digits {
		return 0, false
	}
	n, err := strconv.Atoi(s[:end])
	if err != nil {
		return 0, false
	}
	return n, true
}

// intOr imita `parseInt(v) || def`: inválido ou zero cai no padrão.
func intOr(v string, def int) int {
	n, ok := parseIntPrefix(v)
	if !ok || n == 0 {
		return def
	}
	return n
}

// intDefault imita `parseInt(v || def)`: só vazio ou inválido cai no padrão (zero e negativo valem).
func intDefault(v string, def int) int {
	n, ok := parseIntPrefix(v)
	if !ok {
		return def
	}
	return n
}

func msMin(v string, defMs, minMs int) time.Duration {
	return time.Duration(max(minMs, intDefault(v, defMs))) * time.Millisecond
}
