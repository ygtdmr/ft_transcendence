package config

import (
	"errors"
	"os"
	"strings"

	"github.com/melmut-42/ft_transcendence/backend/shared/originguard"
)

// loadPublicOrigin reads PUBLIC_ORIGIN, the deployment's single public origin.
// The public listener refuses a cookie-authenticated write (POST, PUT, PATCH,
// DELETE) from any other origin, as the Web BFF and the ingress do in front of
// it. It is required in production; elsewhere an empty value leaves the check
// off, for local runs without a browser.
//
// Errors:
//
//   - PUBLIC_ORIGIN is unset in production.
//   - PUBLIC_ORIGIN is not an http(s) origin without a path.
func (cfg *Config) loadPublicOrigin() error {
	cfg.PublicOrigin = strings.TrimSpace(os.Getenv("PUBLIC_ORIGIN"))
	if cfg.PublicOrigin == "" {
		if cfg.Environment == "production" {
			return errors.New("PUBLIC_ORIGIN is required in production")
		}
		return nil
	}
	if _, err := originguard.New(cfg.PublicOrigin); err != nil {
		return errors.New("PUBLIC_ORIGIN must be the public origin, such as https://host[:port], with no path")
	}
	return nil
}
