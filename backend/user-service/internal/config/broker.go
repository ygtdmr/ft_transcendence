package config

import (
	"errors"
	"net/url"
	"os"
	"strings"
)

// loadBroker reads RABBITMQ_URL for the outbox relay.
//
// The URL is required in production. When absent outside production the relay
// is not started and user events are not published. Errors never contain the URL.
func (cfg *Config) loadBroker() error {
	cfg.BrokerURL = strings.TrimSpace(os.Getenv("RABBITMQ_URL"))
	if cfg.BrokerURL == "" {
		if cfg.Environment == "production" {
			return errors.New("RABBITMQ_URL is required in production")
		}
		return nil
	}
	parsed, err := url.Parse(cfg.BrokerURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "amqp" && parsed.Scheme != "amqps") {
		return errors.New("RABBITMQ_URL must be an amqp:// or amqps:// URL with a host")
	}
	return nil
}
