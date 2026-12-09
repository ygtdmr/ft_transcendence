// Package web serves the status page, its stylesheet, the JSON status and the
// service's own health endpoints.
package web

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/backups"
	"github.com/melmut-42/ft_transcendence/backend/status-service/internal/monitor"
)

//go:embed assets/status.html assets/status.css
var assets embed.FS

var page = template.Must(template.New("status.html").ParseFS(assets, "assets/status.html"))

// readMethods are answered on the public routes: HEAD too, which gin does not add by itself.
var readMethods = []string{http.MethodGet, http.MethodHead}

// Source gives the latest snapshot.
type Source interface {
	Snapshot() monitor.Snapshot
	Ready() bool
}

// NewRouter returns the routes:
//
//	GET /status       the page (HTML, server-rendered, no script)
//	GET /status.css   its stylesheet
//	GET /status.json  the same data for machines
//	GET /healthz      liveness
//	GET /readyz       ready once the first poll has finished
func NewRouter(source Source, logger *slog.Logger, now func() time.Time) *gin.Engine {
	if now == nil {
		now = time.Now
	}
	css, err := assets.ReadFile("assets/status.css")
	if err != nil {
		panic(err)
	}
	router := gin.New()
	router.Use(gin.Recovery())

	router.Match(readMethods, "/status", func(c *gin.Context) {
		lang := pickLanguage(c.Query("lang"), c.GetHeader("Accept-Language"))
		var body bytes.Buffer
		if err := page.Execute(&body, newView(source.Snapshot(), lang, now().UTC())); err != nil {
			logger.Error("status_page_render_failed", "error", err)
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Header("Content-Language", lang)
		c.Data(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
	})
	router.Match(readMethods, "/status.css", func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/css; charset=utf-8", css)
	})
	router.Match(readMethods, "/status.json", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, source.Snapshot())
	})
	router.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	router.GET("/readyz", func(c *gin.Context) {
		if !source.Ready() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "starting"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	return router
}

// view is what the template reads: every text already translated.
type view struct {
	Lang      string
	T         map[string]string
	Overall   string
	Headline  string
	Updated   string
	Services  []serviceRow
	Backups   *backupRow
	Languages []languageLink
}

type serviceRow struct {
	Name    string
	Up      bool
	Status  string
	Latency string
	Since   string
}

type backupRow struct {
	State  string
	OK     bool
	Latest string
	Age    string
	Kept   int
	Size   string
	MaxAge string
}

type languageLink struct {
	Code    string
	Current bool
}

func newView(s monitor.Snapshot, lang string, now time.Time) view {
	t := messages[lang]
	v := view{Lang: lang, T: t, Overall: s.Overall, Headline: t[s.Overall], Updated: "—"}
	if s.UpdatedAt != nil {
		v.Updated = formatTime(*s.UpdatedAt)
	}
	for _, c := range s.Services {
		v.Services = append(v.Services, serviceRow{
			Name:    c.Name,
			Up:      c.Status == monitor.StatusUp,
			Status:  t[c.Status],
			Latency: fmt.Sprintf("%d ms", c.LatencyMS),
			Since:   since(t, c.Since, now),
		})
	}
	if s.Backups != nil {
		b := s.Backups
		row := &backupRow{
			State:  t[b.Status],
			OK:     b.Status == backups.StatusOK,
			Latest: t["none"],
			Age:    "—",
			Kept:   b.Count,
			Size:   "—",
			MaxAge: fmt.Sprintf(t["maxAge"], duration(t, time.Duration(b.MaxAgeSeconds)*time.Second)),
		}
		if b.LatestAt != nil {
			row.Latest = formatTime(*b.LatestAt)
			row.Age = since(t, *b.LatestAt, now)
			row.Size = size(b.SizeBytes)
		}
		v.Backups = row
	}
	for _, l := range languages {
		v.Languages = append(v.Languages, languageLink{Code: l, Current: l == lang})
	}
	return v
}

func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05") + " UTC"
}

// since says how long ago t was, in the page's language.
func since(t map[string]string, at, now time.Time) string {
	if at.IsZero() {
		return "—"
	}
	d := now.Sub(at)
	if d < time.Minute {
		return t["justNow"]
	}
	return fmt.Sprintf(t["ago"], duration(t, d))
}

// duration rounds d down to whole minutes, hours or days.
func duration(t map[string]string, d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d %s", int(d/time.Minute), t["unit.minute"])
	case d < 48*time.Hour:
		return fmt.Sprintf("%d %s", int(d/time.Hour), t["unit.hour"])
	default:
		return fmt.Sprintf("%d %s", int(d/(24*time.Hour)), t["unit.day"])
	}
}

func size(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value, exp := float64(bytes)/unit, 0
	for value >= unit && exp < 3 {
		value /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", value, "KMGT"[exp])
}
