package server

import (
	"crypto/subtle"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"floume/wwebjs-whatsmeow/internal/httpapi"
	"floume/wwebjs-whatsmeow/internal/session"
)

type middleware func(http.Handler) http.Handler

// apiKey espelha o middleware `apikey`: com API_KEY configurada, o header x-api-key precisa bater;
// senão 403 {success:false,error:"Invalid API key"}. Sem API_KEY, não confere nada.
func apiKey(key string) middleware {
	return func(next http.Handler) http.Handler {
		if key == "" {
			return next
		}
		expected := []byte(key)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got := []byte(r.Header.Get("x-api-key"))
			if subtle.ConstantTimeCompare(got, expected) != 1 {
				httpapi.SendError(w, http.StatusForbidden, "Invalid API key")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

var sessionNamePattern = regexp.MustCompile(`^[\w-]+$`)

// sessionName espelha `sessionNameValidation`: 422 quando o id não é alfanumérico, _ ou -.
func sessionName(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sessionNamePattern.MatchString(httpapi.SessionID(r)) {
			httpapi.SendError(w, http.StatusUnprocessableEntity, "Session should be alphanumerical or -")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sessionConnected espelha `sessionValidation`: 404 session_not_found ou session_not_connected.
func sessionConnected(validate func(string) session.Validation) middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if v := validate(httpapi.SessionID(r)); !v.Success {
				httpapi.SendError(w, http.StatusNotFound, v.Message)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

const rateLimitMessage = "You can't make any more requests at the moment. Try again later"

type rateWindow struct {
	hits  int
	reset time.Time
}

// rateLimiter é a janela fixa por IP do express-rate-limit: até `limit` requisições a cada `window`.
// Acima disso responde 429 com a mesma mensagem e os headers X-RateLimit-* e Retry-After.
type rateLimiter struct {
	limit      int
	window     time.Duration
	trustProxy bool
	now        func() time.Time

	mu      sync.Mutex
	clients map[string]*rateWindow
}

func newRateLimiter(limit int, window time.Duration, trustProxy bool) *rateLimiter {
	return &rateLimiter{limit: limit, window: window, trustProxy: trustProxy, now: time.Now, clients: make(map[string]*rateWindow)}
}

func (rl *rateLimiter) hit(key string) (hits int, reset time.Time) {
	now := rl.now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.clients) > 10000 {
		for k, w := range rl.clients {
			if !now.Before(w.reset) {
				delete(rl.clients, k)
			}
		}
	}
	w, ok := rl.clients[key]
	if !ok || !now.Before(w.reset) {
		w = &rateWindow{reset: now.Add(rl.window)}
		rl.clients[key] = w
	}
	w.hits++
	return w.hits, w.reset
}

func (rl *rateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits, reset := rl.hit(clientIP(r, rl.trustProxy))
		remaining := max(rl.limit-hits, 0)
		header := w.Header()
		header.Set("X-RateLimit-Limit", strconv.Itoa(rl.limit))
		header.Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		header.Set("X-RateLimit-Reset", strconv.FormatInt(int64(math.Ceil(float64(reset.UnixMilli())/1000)), 10))
		if hits > rl.limit {
			retryAfter := int(math.Ceil(reset.Sub(rl.now()).Seconds()))
			header.Set("Retry-After", strconv.Itoa(max(retryAfter, 0)))
			header.Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(rateLimitMessage))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP devolve o IP do cliente. Com TRUST_PROXY, vale o primeiro endereço de X-Forwarded-For
// (o `req.ip` do Express com trust proxy = true).
func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			first, _, _ := strings.Cut(forwarded, ",")
			if ip := strings.TrimSpace(first); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// cors espelha `cors({ origin: ALLOWED_ORIGINS?.split(',') || '*', credentials: true })`.
func cors(allowedOrigins []string) middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := w.Header()
			if len(allowedOrigins) == 0 {
				header.Set("Access-Control-Allow-Origin", "*")
			} else {
				header.Add("Vary", "Origin")
				origin := r.Header.Get("Origin")
				for _, allowed := range allowedOrigins {
					if origin != "" && origin == allowed {
						header.Set("Access-Control-Allow-Origin", origin)
						break
					}
				}
			}
			header.Set("Access-Control-Allow-Credentials", "true")
			if r.Method == http.MethodOptions {
				header.Set("Access-Control-Allow-Methods", "GET,HEAD,PUT,PATCH,POST,DELETE")
				if requested := r.Header.Get("Access-Control-Request-Headers"); requested != "" {
					header.Set("Access-Control-Allow-Headers", requested)
					header.Add("Vary", "Access-Control-Request-Headers")
				}
				header.Set("Content-Length", "0")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
