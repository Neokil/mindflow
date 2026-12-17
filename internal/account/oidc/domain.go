// Package oidc signs users in through an OpenID Connect provider.
package oidc

import (
	"fmt"
	"net/url"
	"strings"
)

// Config is the operator's provider configuration.
type Config struct {
	Enabled              bool   `json:"enabled"`
	DisablePasswordLogin bool   `json:"disablePasswordLogin"`
	Issuer               string `json:"issuer"`
	ClientID             string `json:"clientId"`
	ClientSecret         string `json:"clientSecret,omitempty"`
	ButtonLabel          string `json:"buttonLabel"`
	// AdminGroup makes the provider authoritative for roles when set.
	AdminGroup  string `json:"adminGroup"`
	GroupsClaim string `json:"groupsClaim"`
}

// PasswordLoginEnabled is true unless an active provider replaces passwords.
func (c Config) PasswordLoginEnabled() bool { return !c.Enabled || !c.DisablePasswordLogin }

const (
	defaultGroupsClaim = "groups"
	maxLabelLength     = 60
)

// normalize trims input and applies defaults.
func (c Config) normalize() Config {
	c.Issuer = strings.TrimSpace(c.Issuer)
	c.ClientID = strings.TrimSpace(c.ClientID)
	c.ButtonLabel = strings.TrimSpace(c.ButtonLabel)
	c.AdminGroup = strings.TrimSpace(c.AdminGroup)
	c.GroupsClaim = strings.TrimSpace(c.GroupsClaim)
	if c.GroupsClaim == "" {
		c.GroupsClaim = defaultGroupsClaim
	}
	if !c.Enabled {
		c.DisablePasswordLogin = false
	}

	return c
}

// validate checks an enabled configuration before the provider is contacted.
func (c Config) validate(dev bool) error {
	issuer, err := url.Parse(c.Issuer)
	if err != nil || issuer.Host == "" || issuer.User != nil || issuer.RawQuery != "" || issuer.Fragment != "" || (issuer.Scheme != "https" && (!dev || issuer.Scheme != "http")) {
		return invalid("Enter the HTTPS issuer URL of your provider.")
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		return invalid("Enter the client ID and client secret.")
	}
	if len(c.ButtonLabel) > maxLabelLength {
		return invalid("Use a shorter button label.")
	}

	return nil
}

// Error is a safe domain failure with a stable API code.
type Error struct{ Code, Message string }

// Error returns the safe domain failure message.
func (e *Error) Error() string { return e.Message }

// FailureCode identifies the domain failure to the HTTP boundary.
func (e *Error) FailureCode() string { return e.Code }

// UserMessage returns the failure text that may be shown to the caller.
func (e *Error) UserMessage() string     { return e.Message }
func failure(code, message string) error { return &Error{Code: code, Message: message} }
func invalid(message string) error       { return failure("validation_failed", message) }

func wrap(operation string, err error) error {
	if err == nil {
		return nil
	}

	return fmt.Errorf("%s: %w", operation, err)
}
