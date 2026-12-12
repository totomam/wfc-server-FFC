package main

import (
	"errors"
	"net/url"
)

// Batch 16 config keys (all optional; embedded in Config, so they sit at the top level of ffcbot.json):
//
//	"restore_url": "http://66.42.113.101/ffc/restore_fc"   the self-service restore page /error 60000 points to
//	                                                       (default: DefaultRestoreURL, the page so far)
type Batch16 struct {
	RestoreURL string `json:"restore_url,omitempty"`
}

// DefaultRestoreURL: the game server's self-service restore page (wwfc /ffc/restore_fc), the value before batch 16.
const DefaultRestoreURL = "http://66.42.113.101/ffc/restore_fc"

func (c *Config) validateBatch16() []error {
	var errs []error
	if u := c.RestoreURL; u != "" {
		p, err := url.Parse(u)
		if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			errs = append(errs, errors.New("restore_url must be an http:// or https:// URL"))
		}
	}
	return errs
}

// Restore: the restore page URL for /error (the config's restore_url, else DefaultRestoreURL).
func (c *Config) Restore() string {
	if c.RestoreURL != "" {
		return c.RestoreURL
	}
	return DefaultRestoreURL
}
