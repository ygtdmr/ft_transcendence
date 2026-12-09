// Package probe checks one component: an HTTP readiness endpoint or a TCP port.
package probe

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/config"
)

// Prober checks targets with a fixed timeout per probe.
type Prober struct {
	client  *http.Client
	dialer  *net.Dialer
	timeout time.Duration
}

// New returns a Prober whose probes give up after timeout.
func New(timeout time.Duration) *Prober {
	return &Prober{
		// No redirects: a readiness endpoint answers itself.
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		dialer:  &net.Dialer{},
		timeout: timeout,
	}
}

// Probe reports whether t is up. It never returns an error: an unreachable
// component is a result, not a failure of the prober.
func (p *Prober) Probe(ctx context.Context, t config.Target) bool {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	switch t.Kind {
	case config.KindHTTP:
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.Address, nil)
		if err != nil {
			return false
		}
		resp, err := p.client.Do(req)
		if err != nil {
			return false
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		return resp.StatusCode >= 200 && resp.StatusCode < 300
	case config.KindTCP:
		conn, err := p.dialer.DialContext(ctx, "tcp", t.Address)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	default:
		return false
	}
}
