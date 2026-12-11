package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrInvalidURL: a URL não é válida.
	ErrInvalidURL = errors.New("invalid media url")
	// ErrInvalidURLProtocol: só http e https.
	ErrInvalidURLProtocol = errors.New("invalid media url protocol")
	// ErrTooLarge: o arquivo passa de MAX_ATTACHMENT_SIZE.
	ErrTooLarge = errors.New("media too large")
	// ErrFetchFailed: a URL não respondeu com sucesso. O detalhe vai só para o log.
	ErrFetchFailed = errors.New("media url download failed")
)

const (
	fetchTimeout = 60 * time.Second
	maxRedirects = 5
)

// NewFetchClient cria o cliente HTTP usado para baixar mídia por URL.
//
// Quem chama a rota já passou pelo x-api-key (o api/ do CRM), e as URLs legítimas incluem endereços
// internos do próprio CRM, então redes privadas não são bloqueadas. Fica bloqueado o link-local
// (169.254.0.0/16 e fe80::/10), onde vivem os serviços de metadados, checado no IP já resolvido.
func NewFetchClient() *http.Client {
	dialer := &net.Dialer{
		Timeout: 15 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if ip := net.ParseIP(host); ip != nil && (ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()) {
				return fmt.Errorf("endereço não permitido: %s", host)
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: fetchTimeout,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConns:          4,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("redirecionamentos demais")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return ErrInvalidURLProtocol
			}
			return nil
		},
	}
}

// FetchURL baixa a mídia de uma URL http(s), recusando o que passar de maxBytes.
// O mimetype vem do Content-Type; o nome, do Content-Disposition ou do caminho da URL.
func FetchURL(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) (Input, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" {
		return Input{}, ErrInvalidURL
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return Input{}, ErrInvalidURLProtocol
	}
	if parsed.Host == "" {
		return Input{}, ErrInvalidURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return Input{}, ErrInvalidURL
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrInvalidURLProtocol) {
			return Input{}, ErrInvalidURLProtocol
		}
		return Input{}, fmt.Errorf("%w: %v", ErrFetchFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Input{}, fmt.Errorf("%w: status %d", ErrFetchFailed, resp.StatusCode)
	}
	if maxBytes > 0 && resp.ContentLength > maxBytes {
		return Input{}, ErrTooLarge
	}
	reader := io.Reader(resp.Body)
	if maxBytes > 0 {
		reader = io.LimitReader(resp.Body, maxBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return Input{}, fmt.Errorf("%w: %v", ErrFetchFailed, err)
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return Input{}, ErrTooLarge
	}
	if len(data) == 0 {
		return Input{}, ErrEmptyMedia
	}

	mimetype := strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0])
	if mimetype == "" {
		mimetype = defaultMimetype
	}
	return Input{Data: data, Mimetype: mimetype, Filename: filenameFrom(resp.Header.Get("Content-Disposition"), parsed)}, nil
}

func filenameFrom(disposition string, u *url.URL) string {
	if disposition != "" {
		if _, params, err := mime.ParseMediaType(disposition); err == nil && params["filename"] != "" {
			return path.Base(strings.ReplaceAll(params["filename"], "\\", "/"))
		}
	}
	if base := path.Base(u.Path); base != "" && base != "." && base != "/" {
		return base
	}
	return ""
}
