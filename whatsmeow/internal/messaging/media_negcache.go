package messaging

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"

	"floume/wwebjs-whatsmeow/internal/media"
)

// Mídia que o servidor do WhatsApp já respondeu 403/404/410 (expirada ou sem URL) não volta com nova
// tentativa: repetir o download em laço só gera tráfego inútil. O resultado negativo fica guardado por
// mensagem durante mediaNegativeTTL. Não há pedido de reenvio ao celular (media retry receipt): ele
// também sairia com push e o iPhone teria de abrir o WhatsApp.
const (
	mediaNegativeTTL = 6 * time.Hour
	// Acima disto, cada gravação varre e descarta as entradas vencidas.
	mediaNegativeSweepAt = 4096
)

type mediaNegativeCache struct {
	mu      sync.Mutex
	entries map[string]mediaNegativeEntry
}

type mediaNegativeEntry struct {
	err     error
	expires time.Time
}

// isMediaGone diz se o erro do download é definitivo (a mídia não está mais no servidor).
func isMediaGone(err error) bool {
	return errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith403) ||
		errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) ||
		errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410) ||
		errors.Is(err, whatsmeow.ErrNoURLPresent)
}

func (c *mediaNegativeCache) get(key string, now time.Time) (error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(e.expires) {
		delete(c.entries, key)
		return nil, false
	}
	return e.err, true
}

func (c *mediaNegativeCache) put(key string, err error, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]mediaNegativeEntry)
	}
	if len(c.entries) >= mediaNegativeSweepAt {
		for k, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, k)
			}
		}
	}
	c.entries[key] = mediaNegativeEntry{err: err, expires: now.Add(mediaNegativeTTL)}
}

// downloadAttachment baixa o anexo respeitando o cache negativo da mensagem.
func (s *Service) downloadAttachment(ctx context.Context, sess *Session, messageID string, att media.Attachment) ([]byte, error) {
	key := sess.ID + "/" + messageID
	now := s.cfg.Now()
	if cached, ok := s.mediaGone.get(key, now); ok {
		return nil, cached
	}
	data, err := sess.Client.Download(ctx, att.Message)
	if err != nil && isMediaGone(err) {
		s.mediaGone.put(key, err, s.cfg.Now())
	}
	return data, err
}
