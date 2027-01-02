package main

import (
	"fmt"
	"strings"
)

// Batch 22 config keys (all optional, embedded in Config, so they sit at the top level of ffcbot.json). SIGHUP
// reloads them (guilds.go reloadConfig).
//
//	"tier_labels": ["S+","S",...]       the vivosaur tier list's tiers, best first (tierlist.go), also the tiers
//	                                       offered on the looking-for-battle board (lfb.go). Missing = DefaultTierLabels.
//	                                       At most 10 labels of at most 16 characters, no "@" or "<", no duplicates
//	                                       ("+" and "*" are fine: S+, D*; shown escaped, so D* never italicises).
//	"vivosaur_names": ["Aeros", ...]       optional and redundant since batch 23 (the official roster is embedded,
//	                                       roster.go); still accepted and merged into /mod tier-set autocomplete.
type Batch22 struct {
	TierLabels    []string `json:"tier_labels,omitempty"`
	VivosaurNames []string `json:"vivosaur_names,omitempty"`
}

// DefaultTierLabels: the tiers when tier_labels is empty (batch 23: the community list's tiers, best first; D* =
// rated without the banned Infection skill). Every tier of the embedded roster is one of them (batch23_test.go).
var DefaultTierLabels = []string{"S+", "S", "A", "B", "C", "D", "D*", "E", "F"}

const (
	maxTierLabels     = 10
	maxTierLabelRunes = 16
	maxVivosaurNames  = 1000
)

// Tiers: the configured tier labels, else DefaultTierLabels.
func (c *Config) Tiers() []string {
	if len(c.TierLabels) > 0 {
		return c.TierLabels
	}
	return DefaultTierLabels
}

// TierLabel: the configured label equal (ignoring case) to s; ok=false when there is none.
func (c *Config) TierLabel(s string) (string, bool) {
	s = strings.TrimSpace(s)
	for _, l := range c.Tiers() {
		if strings.EqualFold(l, s) {
			return l, true
		}
	}
	return "", false
}

// ValidTierLabels: the tier_labels rules.
func ValidTierLabels(labels []string) []error {
	var errs []error
	if len(labels) > maxTierLabels {
		errs = append(errs, fmt.Errorf("tier_labels: at most %d labels", maxTierLabels))
	}
	seen := map[string]bool{}
	for k, l := range labels {
		n := len([]rune(l))
		if n == 0 || n > maxTierLabelRunes || strings.TrimSpace(l) != l || strings.ContainsAny(l, "@<\n\r") {
			errs = append(errs, fmt.Errorf("tier_labels[%d]: 1 to %d characters, no spaces around it, no \"@\" or \"<\"", k, maxTierLabelRunes))
		}
		if key := strings.ToLower(l); seen[key] {
			errs = append(errs, fmt.Errorf("tier_labels[%d]: duplicate %q", k, l))
		} else {
			seen[key] = true
		}
	}
	return errs
}

func (c *Config) validateBatch22() []error {
	errs := ValidTierLabels(c.TierLabels)
	if len(c.VivosaurNames) > maxVivosaurNames {
		errs = append(errs, fmt.Errorf("vivosaur_names: at most %d names", maxVivosaurNames))
	}
	for k, n := range c.VivosaurNames {
		if SanitizeVivoName(n) != n || n == "" {
			errs = append(errs, fmt.Errorf("vivosaur_names[%d]: a plain name of at most %d characters (no \"@\", \"<\", \">\" or backticks)", k, vivoNameMax))
		}
	}
	return errs
}
