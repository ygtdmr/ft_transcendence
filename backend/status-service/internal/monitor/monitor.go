// Package monitor polls every target on a fixed interval and keeps the latest
// snapshot for the status page.
package monitor

import (
	"context"
	"sync"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/backups"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/config"
)

// Component states.
const (
	StatusUp   = "UP"
	StatusDown = "DOWN"
)

// Overall states.
const (
	// OverallOperational: every component is up and the newest backup is fresh.
	OverallOperational = "operational"
	// OverallDegraded: a component is down, or backups are missing, stale or unreadable.
	OverallDegraded = "degraded"
	// OverallStarting: no poll has finished yet.
	OverallStarting = "starting"
)

// Prober checks one target.
type Prober interface {
	Probe(ctx context.Context, t config.Target) bool
}

// BackupScanner reports the backups volume as of now.
type BackupScanner func(now time.Time) backups.Report

// Component is one target's latest result.
type Component struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
	// Since is when the component entered its current status, as seen by this
	// service (its start for a component that never changed).
	Since time.Time `json:"since"`
}

// Snapshot is the state the page shows.
type Snapshot struct {
	Overall   string          `json:"overall"`
	UpdatedAt *time.Time      `json:"updated_at,omitempty"`
	Services  []Component     `json:"services"`
	Backups   *backups.Report `json:"backups,omitempty"`
}

// Monitor polls the targets and holds the latest snapshot.
type Monitor struct {
	targets []config.Target
	prober  Prober
	scan    BackupScanner
	now     func() time.Time

	mu       sync.RWMutex
	snapshot Snapshot
	ready    bool
}

// New returns a Monitor. scan may be nil when backups are not reported; now may
// be nil for time.Now.
func New(targets []config.Target, prober Prober, scan BackupScanner, now func() time.Time) *Monitor {
	if now == nil {
		now = time.Now
	}
	services := make([]Component, len(targets))
	for i, t := range targets {
		services[i] = Component{Name: t.Name, Status: StatusDown}
	}
	return &Monitor{
		targets:  targets,
		prober:   prober,
		scan:     scan,
		now:      now,
		snapshot: Snapshot{Overall: OverallStarting, Services: services},
	}
}

// Run polls once at once, then every interval until ctx ends.
func (m *Monitor) Run(ctx context.Context, interval time.Duration) {
	m.Poll(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.Poll(ctx)
		}
	}
}

// Poll probes every target concurrently and stores the new snapshot.
func (m *Monitor) Poll(ctx context.Context) {
	type result struct {
		up      bool
		latency time.Duration
	}
	results := make([]result, len(m.targets))
	var wg sync.WaitGroup
	for i, t := range m.targets {
		wg.Add(1)
		go func(i int, t config.Target) {
			defer wg.Done()
			start := time.Now()
			up := m.prober.Probe(ctx, t)
			results[i] = result{up: up, latency: time.Since(start)}
		}(i, t)
	}
	wg.Wait()

	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	overall := OverallOperational
	services := make([]Component, len(m.targets))
	for i, t := range m.targets {
		status := StatusDown
		if results[i].up {
			status = StatusUp
		} else {
			overall = OverallDegraded
		}
		previous := m.snapshot.Services[i]
		since := previous.Since
		if !m.ready || previous.Status != status {
			since = now
		}
		services[i] = Component{Name: t.Name, Status: status, LatencyMS: results[i].latency.Milliseconds(), Since: since}
	}
	var report *backups.Report
	if m.scan != nil {
		r := m.scan(now)
		report = &r
		if r.Status != backups.StatusOK {
			overall = OverallDegraded
		}
	}
	m.snapshot = Snapshot{Overall: overall, UpdatedAt: &now, Services: services, Backups: report}
	m.ready = true
}

// Snapshot returns a copy of the latest snapshot.
func (m *Monitor) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.snapshot
	s.Services = append([]Component(nil), m.snapshot.Services...)
	return s
}

// Ready reports whether a poll has finished.
func (m *Monitor) Ready() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ready
}
