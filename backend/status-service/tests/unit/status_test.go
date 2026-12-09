package unit

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/backups"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/config"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/monitor"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/probe"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/web"
)

func init() { gin.SetMode(gin.TestMode) }

func env(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := values[name]
		return v, ok
	}
}

func TestParseTargets(t *testing.T) {
	targets, err := config.ParseTargets("auth-service=http://auth-service.private:8080/readyz, postgres=tcp://postgres:5432")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := []config.Target{
		{Name: "auth-service", Kind: config.KindHTTP, Address: "http://auth-service.private:8080/readyz"},
		{Name: "postgres", Kind: config.KindTCP, Address: "postgres:5432"},
	}
	if len(targets) != len(want) {
		t.Fatalf("want %d targets, got %d", len(want), len(targets))
	}
	for i := range want {
		if targets[i] != want[i] {
			t.Fatalf("target %d: want %+v, got %+v", i, want[i], targets[i])
		}
	}
}

func TestParseTargetsRefusesBadEntries(t *testing.T) {
	for _, raw := range []string{
		"",
		"auth-service",
		"Auth=http://a:1/readyz",
		"a=http://x:1/readyz,a=http://y:1/readyz",
		"a=https://x:1/readyz",
		"a=tcp://postgres",
		"a=http://user:secret@x:1/readyz",
	} {
		if _, err := config.ParseTargets(raw); err == nil {
			t.Errorf("%q: want an error", raw)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: the error repeats the address: %v", raw, err)
		}
	}
}

func TestLoadNeedsTargets(t *testing.T) {
	if _, err := config.Load(env(map[string]string{})); err == nil || !strings.Contains(err.Error(), "STATUS_TARGETS") {
		t.Fatalf("want a STATUS_TARGETS problem, got %v", err)
	}
	cfg, err := config.Load(env(map[string]string{"STATUS_TARGETS": "db=tcp://postgres:5432", "BACKUP_DIR": "/backups"}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.PollInterval != 10*time.Second || cfg.BackupMaxAge != 26*time.Hour || cfg.BackupDir != "/backups" {
		t.Fatalf("defaults: %+v", cfg)
	}
	if _, err := config.Load(env(map[string]string{"STATUS_TARGETS": "db=tcp://postgres:5432", "STATUS_POLL_INTERVAL": "2s", "STATUS_PROBE_TIMEOUT": "3s"})); err == nil {
		t.Fatal("a probe timeout longer than the interval must be refused")
	}
}

func TestProberHTTPAndTCP(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer ok.Close()
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failing.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer slow.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	open := listener.Addr().String()
	closedListener, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := closedListener.Addr().String()
	closedListener.Close()
	defer listener.Close()

	p := probe.New(100 * time.Millisecond)
	cases := []struct {
		target config.Target
		want   bool
	}{
		{config.Target{Name: "ok", Kind: config.KindHTTP, Address: ok.URL}, true},
		{config.Target{Name: "503", Kind: config.KindHTTP, Address: failing.URL}, false},
		{config.Target{Name: "slow", Kind: config.KindHTTP, Address: slow.URL}, false},
		{config.Target{Name: "open", Kind: config.KindTCP, Address: open}, true},
		{config.Target{Name: "closed", Kind: config.KindTCP, Address: closed}, false},
	}
	for _, c := range cases {
		if got := p.Probe(context.Background(), c.target); got != c.want {
			t.Errorf("%s: want %v, got %v", c.target.Name, c.want, got)
		}
	}
}

func makeBackup(t *testing.T, dir, name string, complete bool) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "auth.dump"), make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	if complete {
		if err := os.WriteFile(filepath.Join(path, backups.ManifestName), []byte("ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScanBackups(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()

	if r := backups.Scan(filepath.Join(dir, "missing"), 26*time.Hour, now); r.Status != backups.StatusMissing || r.Count != 0 {
		t.Fatalf("missing dir: %+v", r)
	}
	if r := backups.Scan(dir, 26*time.Hour, now); r.Status != backups.StatusMissing {
		t.Fatalf("empty dir: %+v", r)
	}

	makeBackup(t, dir, "20261208T020000Z", true)
	makeBackup(t, dir, "20261209T020000Z", true)
	makeBackup(t, dir, "20261209T110000Z", false)        // no MANIFEST: still being written
	makeBackup(t, dir, "20261209T113000Z.partial", true) // never renamed
	makeBackup(t, dir, "notes", true)

	r := backups.Scan(dir, 26*time.Hour, now)
	if r.Status != backups.StatusOK || r.Count != 2 || r.Latest != "20261209T020000Z" {
		t.Fatalf("scan: %+v", r)
	}
	if r.AgeSeconds == nil || *r.AgeSeconds != 10*3600 {
		t.Fatalf("age: %+v", r.AgeSeconds)
	}
	if r.SizeBytes != 2048+3 {
		t.Fatalf("size: want %d, got %d", 2048+3, r.SizeBytes)
	}
	if r := backups.Scan(dir, 26*time.Hour, now.Add(48*time.Hour)); r.Status != backups.StatusStale {
		t.Fatalf("two days later: want STALE, got %+v", r)
	}
}

type fakeProber struct {
	mu sync.Mutex
	up map[string]bool
}

func (f *fakeProber) Probe(_ context.Context, t config.Target) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.up[t.Name]
}

func (f *fakeProber) set(name string, up bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.up[name] = up
}

func TestMonitorOverallAndTransitions(t *testing.T) {
	targets := []config.Target{{Name: "a", Kind: config.KindTCP, Address: "a:1"}, {Name: "b", Kind: config.KindTCP, Address: "b:1"}}
	prober := &fakeProber{up: map[string]bool{"a": true, "b": true}}
	clock := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	backupState := backups.StatusOK
	scan := func(time.Time) backups.Report { return backups.Report{Status: backupState} }
	m := monitor.New(targets, prober, scan, now)

	if m.Ready() || m.Snapshot().Overall != monitor.OverallStarting {
		t.Fatal("before the first poll the monitor is starting and not ready")
	}
	m.Poll(context.Background())
	s := m.Snapshot()
	if !m.Ready() || s.Overall != monitor.OverallOperational {
		t.Fatalf("all up: %+v", s)
	}
	firstSince := s.Services[1].Since

	clock = clock.Add(time.Minute)
	prober.set("b", false)
	m.Poll(context.Background())
	s = m.Snapshot()
	if s.Overall != monitor.OverallDegraded || s.Services[1].Status != monitor.StatusDown {
		t.Fatalf("b down: %+v", s)
	}
	if !s.Services[1].Since.Equal(clock) || !s.Services[0].Since.Equal(firstSince) {
		t.Fatalf("since moves only on a change: %+v", s.Services)
	}

	prober.set("b", true)
	backupState = backups.StatusStale
	m.Poll(context.Background())
	if s = m.Snapshot(); s.Overall != monitor.OverallDegraded {
		t.Fatalf("a stale backup degrades the overall state: %+v", s)
	}
}

type fixedSource struct{ snapshot monitor.Snapshot }

func (f fixedSource) Snapshot() monitor.Snapshot { return f.snapshot }
func (f fixedSource) Ready() bool                { return f.snapshot.UpdatedAt != nil }

func get(t *testing.T, h http.Handler, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPageLanguagesAndContent(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	latest := time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)
	age := int64(10 * 3600)
	snapshot := monitor.Snapshot{
		Overall:   monitor.OverallDegraded,
		UpdatedAt: &now,
		Services: []monitor.Component{
			{Name: "auth-service", Status: monitor.StatusUp, LatencyMS: 3, Since: now.Add(-time.Hour)},
			{Name: "<script>", Status: monitor.StatusDown, LatencyMS: 2000, Since: now},
		},
		Backups: &backups.Report{Status: backups.StatusOK, Latest: "20261209T020000Z", LatestAt: &latest, AgeSeconds: &age, Count: 3, SizeBytes: 5 << 20, MaxAgeSeconds: 26 * 3600},
	}
	router := web.NewRouter(fixedSource{snapshot}, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })

	cases := []struct {
		path, accept, lang, headline string
	}{
		{"/status", "", "en", "Some systems are degraded"},
		{"/status", "fr-FR,fr;q=0.9,en;q=0.5", "fr", "Certains systèmes sont perturbés"},
		{"/status?lang=tr", "fr", "tr", "Bazı sistemlerde sorun var"},
		{"/status?lang=de", "de-DE", "en", "Some systems are degraded"},
	}
	for _, c := range cases {
		rec := get(t, router, c.path, map[string]string{"Accept-Language": c.accept})
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `<html lang="`+c.lang+`">`) || !strings.Contains(body, c.headline) {
			t.Errorf("%s (%s): want lang %s and %q, got %d", c.path, c.accept, c.lang, c.headline, rec.Code)
		}
	}
	body := get(t, router, "/status", nil).Body.String()
	for _, want := range []string{"auth-service", "3 ms", "10 h ago", "5.0 MiB", "2026-12-09 02:00:00 UTC", "&lt;script&gt;"} {
		if !strings.Contains(body, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(body, "<script") {
		t.Error("the page carries a script or an unescaped name")
	}
}

func TestJSONAndHealth(t *testing.T) {
	now := time.Now().UTC()
	snapshot := monitor.Snapshot{Overall: monitor.OverallOperational, UpdatedAt: &now, Services: []monitor.Component{{Name: "a", Status: monitor.StatusUp}}}
	router := web.NewRouter(fixedSource{snapshot}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)

	rec := get(t, router, "/status.json", nil)
	var decoded monitor.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil || decoded.Overall != monitor.OverallOperational || len(decoded.Services) != 1 {
		t.Fatalf("json: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("the JSON must not be cached")
	}
	head := httptest.NewRecorder()
	router.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/status", nil))
	if head.Code != http.StatusOK {
		t.Fatalf("HEAD /status: want 200, got %d", head.Code)
	}
	if rec := get(t, router, "/status.css", nil); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("css: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := get(t, router, "/readyz", nil); rec.Code != http.StatusOK {
		t.Fatalf("readyz after a poll: %d", rec.Code)
	}
	starting := web.NewRouter(fixedSource{monitor.Snapshot{Overall: monitor.OverallStarting}}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if rec := get(t, starting, "/readyz", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz before a poll: want 503, got %d", rec.Code)
	}
}
