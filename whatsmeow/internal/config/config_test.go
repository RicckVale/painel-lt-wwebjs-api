package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func envOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestFromEnvDefaults(t *testing.T) {
	c := FromEnv(envOf(nil))

	checks := []struct {
		name      string
		got, want any
	}{
		{"Port", c.Port, "3000"},
		{"SessionsPath", c.SessionsPath, "./sessions"},
		{"APIKey", c.APIKey, ""},
		{"EnableWebhook", c.EnableWebhook, true},
		{"EnableWebSocket", c.EnableWebSocket, false},
		{"BasePath", c.BasePath, "/"},
		{"TrustProxy", c.TrustProxy, false},
		{"RateLimitMax", c.RateLimitMax, 1000},
		{"RateLimitWindow", c.RateLimitWindow, time.Second},
		{"LogLevel", c.LogLevel, "info"},
		{"MaxAttachmentSize", c.MaxAttachmentSize, int64(10000000)},
		{"SetMessagesAsSeen", c.SetMessagesAsSeen, false},
		{"MarkOnlineOnConnect", c.MarkOnlineOnConnect, false},
		{"AutoStartSessions", c.AutoStartSessions, true},
		{"EnableSwaggerEndpoint", c.EnableSwaggerEndpoint, false},
		{"EnableLocalCallbackExample", c.EnableLocalCallbackExample, false},
		{"HistoryWebhookMaxAgeSeconds", c.HistoryWebhookMaxAgeSeconds, 900},
		{"HistoryReadyDebounce", c.HistoryReadyDebounce, 5 * time.Second},
		{"HistoryOnDemandTimeout", c.HistoryOnDemandTimeout, 15 * time.Second},
		{"StoreMaxMessagesPerChat", c.StoreMaxMessagesPerChat, 500},
		{"StorePersistMessagesPerChat", c.StorePersistMessagesPerChat, 200},
		{"SyncFullHistory", c.SyncFullHistory, false},
		{"KeepAliveInterval", c.KeepAliveInterval, 30 * time.Second},
		{"ConnectTimeout", c.ConnectTimeout, 60 * time.Second},
		{"DefaultQueryTimeout", c.DefaultQueryTimeout, 60 * time.Second},
		{"ProbeInterval", c.ProbeInterval, 90 * time.Second},
		{"ProbeTimeout", c.ProbeTimeout, 20 * time.Second},
		{"ProbeMaxFailures", c.ProbeMaxFailures, 2},
		{"InboundSilence", c.InboundSilence, 2 * time.Hour},
	}
	for _, check := range checks {
		if !reflect.DeepEqual(check.got, check.want) {
			t.Errorf("%s = %v, esperado %v", check.name, check.got, check.want)
		}
	}
	if len(c.DisabledCallbacks) != 0 {
		t.Errorf("DisabledCallbacks = %v, esperado vazio", c.DisabledCallbacks)
	}
}

func TestFromEnvReadsSameNamesAsNode(t *testing.T) {
	c := FromEnv(envOf(map[string]string{
		"PORT":                          "7118",
		"SESSIONS_PATH":                 "/dados/sessions",
		"API_KEY":                       "segredo",
		"BASE_WEBHOOK_URL":              "http://crm/webhook/whatsapp",
		"ENABLE_WEBHOOK":                "TRUE",
		"ENABLE_WEBSOCKET":              "true",
		"DISABLED_CALLBACKS":            "message_ack|call",
		"BASE_PATH":                     "/wa",
		"TRUST_PROXY":                   "True",
		"ALLOWED_ORIGINS":               "https://a.com,https://b.com",
		"RATE_LIMIT_MAX":                "50",
		"RATE_LIMIT_WINDOW_MS":          "2500",
		"LOG_LEVEL":                     "debug",
		"MAX_ATTACHMENT_SIZE":           "5000000",
		"SET_MESSAGES_AS_SEEN":          "true",
		"MARK_ONLINE_ON_CONNECT":        "true",
		"AUTO_START_SESSIONS":           "false",
		"ENABLE_SWAGGER_ENDPOINT":       "true",
		"ENABLE_LOCAL_CALLBACK_EXAMPLE": "true",
		"BAILEYS_HISTORY_WEBHOOK_MAX_AGE_SECONDS": "-1",
		"BAILEYS_HISTORY_READY_DEBOUNCE_MS":       "0",
		"BAILEYS_SYNC_FULL_HISTORY":               "true",
		"BAILEYS_PROBE_MAX_FAILURES":              "5",
		"BAILEYS_INBOUND_SILENCE_MS":              "0",
	}))

	if c.Port != "7118" || c.SessionsPath != "/dados/sessions" || c.APIKey != "segredo" {
		t.Errorf("porta, pasta ou chave erradas: %+v", c)
	}
	if !c.EnableWebhook || !c.EnableWebSocket || !c.TrustProxy {
		t.Errorf("booleanos deveriam ser true sem diferenciar maiúsculas: %+v", c)
	}
	if !reflect.DeepEqual(c.DisabledCallbacks, []string{"message_ack", "call"}) {
		t.Errorf("DisabledCallbacks = %v", c.DisabledCallbacks)
	}
	if !reflect.DeepEqual(c.AllowedOrigins, []string{"https://a.com", "https://b.com"}) {
		t.Errorf("AllowedOrigins = %v", c.AllowedOrigins)
	}
	if c.RateLimitMax != 50 || c.RateLimitWindow != 2500*time.Millisecond {
		t.Errorf("rate limit = %d / %v", c.RateLimitMax, c.RateLimitWindow)
	}
	if c.AutoStartSessions {
		t.Error("AUTO_START_SESSIONS=false deveria desligar")
	}
	if !c.SetMessagesAsSeen || !c.MarkOnlineOnConnect || !c.EnableSwaggerEndpoint || !c.EnableLocalCallbackExample || !c.SyncFullHistory {
		t.Errorf("flags opcionais não lidas: %+v", c)
	}
	if c.HistoryWebhookMaxAgeSeconds != -1 {
		t.Errorf("HistoryWebhookMaxAgeSeconds = %d, esperado -1 (sem limite)", c.HistoryWebhookMaxAgeSeconds)
	}
	if c.HistoryReadyDebounce != 0 || c.InboundSilence != 0 {
		t.Errorf("zero explícito deveria valer: debounce=%v silence=%v", c.HistoryReadyDebounce, c.InboundSilence)
	}
	if c.ProbeMaxFailures != 5 || c.MaxAttachmentSize != 5000000 || c.LogLevel != "debug" || c.BasePath != "/wa" {
		t.Errorf("valores numéricos ou texto errados: %+v", c)
	}
}

func TestFromEnvInvalidNumbersFallBack(t *testing.T) {
	c := FromEnv(envOf(map[string]string{
		"RATE_LIMIT_MAX":                      "abc",
		"RATE_LIMIT_WINDOW_MS":                "0",
		"MAX_ATTACHMENT_SIZE":                 "",
		"BAILEYS_KEEP_ALIVE_INTERVAL_MS":      "100",
		"BAILEYS_PROBE_TIMEOUT_MS":            "x",
		"BAILEYS_PROBE_MAX_FAILURES":          "0",
		"BAILEYS_CONNECT_TIMEOUT_MS":          "7000ms",
		"BAILEYS_STORE_MAX_MESSAGES_PER_CHAT": "10",
	}))

	if c.RateLimitMax != 1000 {
		t.Errorf("RATE_LIMIT_MAX inválido deveria cair em 1000, veio %d", c.RateLimitMax)
	}
	if c.RateLimitWindow != time.Second {
		t.Errorf("RATE_LIMIT_WINDOW_MS=0 cai no padrão (parseInt || 1000), veio %v", c.RateLimitWindow)
	}
	if c.KeepAliveInterval != 5*time.Second {
		t.Errorf("keep-alive abaixo do mínimo deveria subir para 5s, veio %v", c.KeepAliveInterval)
	}
	if c.ProbeTimeout != 20*time.Second {
		t.Errorf("probe timeout inválido deveria cair em 20s, veio %v", c.ProbeTimeout)
	}
	if c.ProbeMaxFailures != 1 {
		t.Errorf("probe max failures tem mínimo 1, veio %d", c.ProbeMaxFailures)
	}
	if c.ConnectTimeout != 7*time.Second {
		t.Errorf("parseInt aceita prefixo numérico (7000ms → 7000), veio %v", c.ConnectTimeout)
	}
	if c.StoreMaxMessagesPerChat != 50 {
		t.Errorf("store max tem mínimo 50, veio %d", c.StoreMaxMessagesPerChat)
	}
}

func TestValidateRequiresWebhookURLWhenEnabled(t *testing.T) {
	if err := FromEnv(envOf(nil)).Validate(); err == nil {
		t.Error("webhook ligado sem BASE_WEBHOOK_URL deveria falhar, como no server.js")
	}
	if err := FromEnv(envOf(map[string]string{"ENABLE_WEBHOOK": "false"})).Validate(); err != nil {
		t.Errorf("webhook desligado não exige URL: %v", err)
	}
	if err := FromEnv(envOf(map[string]string{"BASE_WEBHOOK_URL": "http://x"})).Validate(); err != nil {
		t.Errorf("URL presente deveria validar: %v", err)
	}
}

func TestWebhookURLForSessionOverride(t *testing.T) {
	c := FromEnv(envOf(map[string]string{
		"BASE_WEBHOOK_URL":         "http://base",
		"MINHA-SESSAO_WEBHOOK_URL": "http://so-desta",
	}))
	if got := c.WebhookURLFor("minha-sessao"); got != "http://so-desta" {
		t.Errorf("sessão com override = %q", got)
	}
	if got := c.WebhookURLFor("outra"); got != "http://base" {
		t.Errorf("sessão sem override = %q", got)
	}
}

func TestIsEventEnabledAndDatabasePath(t *testing.T) {
	c := FromEnv(envOf(map[string]string{"DISABLED_CALLBACKS": "qr|message", "SESSIONS_PATH": "/tmp/s"}))
	if c.IsEventEnabled("qr") || c.IsEventEnabled("message") {
		t.Error("qr e message estão desligados")
	}
	if !c.IsEventEnabled("ready") {
		t.Error("ready deveria estar ligado")
	}
	if c.DatabasePath() != filepath.Join("/tmp/s", "whatsmeow.db") {
		t.Errorf("DatabasePath = %q", c.DatabasePath())
	}
}

func TestLoadDotenvDoesNotOverrideEnvironment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := "# comentário\n" +
		"WM_TEST_PORT=7118\n" +
		"export WM_TEST_KEY=\"com espaço\"\n" +
		"WM_TEST_SINGLE='a#b'\n" +
		"WM_TEST_INLINE=valor # comentário\n" +
		"WM_TEST_KEEP=do-arquivo\n" +
		"linha sem igual\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"WM_TEST_PORT", "WM_TEST_KEY", "WM_TEST_SINGLE", "WM_TEST_INLINE"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	t.Setenv("WM_TEST_KEEP", "do-ambiente")

	if err := loadDotenv(path); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"WM_TEST_PORT":   "7118",
		"WM_TEST_KEY":    "com espaço",
		"WM_TEST_SINGLE": "a#b",
		"WM_TEST_INLINE": "valor",
		"WM_TEST_KEEP":   "do-ambiente",
	}
	for key, value := range want {
		if got := os.Getenv(key); got != value {
			t.Errorf("%s = %q, esperado %q", key, got, value)
		}
	}
	if err := loadDotenv(filepath.Join(dir, "nao-existe.env")); err != nil {
		t.Errorf("arquivo ausente não é erro: %v", err)
	}
}
