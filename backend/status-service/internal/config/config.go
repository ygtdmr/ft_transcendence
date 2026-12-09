// Package config reads the Status Service's settings from the environment. Every
// problem is collected and reported at once, by variable name only.
package config

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	sharedconfig "github.com/melmut-42/ft_transcendence/backend/shared/config"
	"github.com/melmut-42/ft_transcendence/backend/shared/lifecycle"
)

// ServiceName is the fixed service attribute of every log record.
const ServiceName = "status-service"

// Probe kinds.
const (
	// KindHTTP is up when a GET answers 2xx.
	KindHTTP = "http"
	// KindTCP is up when a TCP connection opens.
	KindTCP = "tcp"
)

// Target is one component the status page reports on.
type Target struct {
	// Name is shown on the page, for example auth-service.
	Name string
	// Kind is KindHTTP or KindTCP.
	Kind string
	// Address is the URL to GET (KindHTTP) or host:port to dial (KindTCP).
	Address string
}

// Config is the validated Status Service configuration.
type Config struct {
	sharedconfig.Common

	// Targets are the components probed on every poll (STATUS_TARGETS).
	Targets []Target
	// PollInterval is the time between two polls (STATUS_POLL_INTERVAL, default 10s).
	PollInterval time.Duration
	// ProbeTimeout bounds one probe (STATUS_PROBE_TIMEOUT, default 2s).
	ProbeTimeout time.Duration
	// BackupDir is the backups volume, mounted read-only (BACKUP_DIR). Empty
	// leaves backups off the page.
	BackupDir string
	// BackupMaxAge is the age after which the newest backup is reported stale
	// (BACKUP_MAX_AGE, default 26h: a daily backup plus two hours).
	BackupMaxAge time.Duration
	// Lifecycle bounds shutdown.
	Lifecycle lifecycle.Options
}

// Load reads and validates the configuration through lookup.
func Load(lookup sharedconfig.LookupFunc) (Config, error) {
	r := sharedconfig.NewReader(lookup)
	cfg := Config{Common: r.Common(ServiceName, 8080)}
	cfg.Logging.Environment = string(cfg.Environment)

	targets, err := ParseTargets(r.Required("STATUS_TARGETS"))
	if err != nil {
		r.Problem("STATUS_TARGETS", err.Error())
	}
	cfg.Targets = targets
	cfg.PollInterval = r.Duration("STATUS_POLL_INTERVAL", 10*time.Second, time.Second, 5*time.Minute)
	cfg.ProbeTimeout = r.Duration("STATUS_PROBE_TIMEOUT", 2*time.Second, 100*time.Millisecond, 30*time.Second)
	if cfg.ProbeTimeout >= cfg.PollInterval {
		r.Problem("STATUS_PROBE_TIMEOUT", "must be shorter than STATUS_POLL_INTERVAL")
	}
	cfg.BackupDir = r.String("BACKUP_DIR", "")
	cfg.BackupMaxAge = r.Duration("BACKUP_MAX_AGE", 26*time.Hour, time.Minute, 30*24*time.Hour)
	cfg.Lifecycle = lifecycle.OptionsFromEnv(r)

	if err := r.Err(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

var targetName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// ParseTargets reads a comma-separated list of name=address entries. An address
// is an http:// URL (probed with GET) or tcp://host:port (probed by dialling).
// The error never repeats an address.
func ParseTargets(raw string) ([]Target, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("must list at least one name=address entry")
	}
	seen := map[string]bool{}
	var targets []Target
	for i, entry := range strings.Split(raw, ",") {
		name, address, ok := strings.Cut(strings.TrimSpace(entry), "=")
		name = strings.TrimSpace(name)
		address = strings.TrimSpace(address)
		if !ok || !targetName.MatchString(name) {
			return nil, fmt.Errorf("entry %d: want name=address with a lowercase name", i+1)
		}
		if seen[name] {
			return nil, fmt.Errorf("entry %d: name %s appears twice", i+1, name)
		}
		seen[name] = true
		parsed, err := url.Parse(address)
		if err != nil || parsed.Host == "" || parsed.User != nil {
			return nil, fmt.Errorf("entry %s: want an http:// or tcp:// address", name)
		}
		switch parsed.Scheme {
		case "http":
			targets = append(targets, Target{Name: name, Kind: KindHTTP, Address: address})
		case "tcp":
			if _, port, err := net.SplitHostPort(parsed.Host); err != nil || port == "" || parsed.Path != "" {
				return nil, fmt.Errorf("entry %s: want tcp://host:port", name)
			}
			targets = append(targets, Target{Name: name, Kind: KindTCP, Address: parsed.Host})
		default:
			return nil, fmt.Errorf("entry %s: want an http:// or tcp:// address", name)
		}
	}
	return targets, nil
}
