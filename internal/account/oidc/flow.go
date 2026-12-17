package oidc

import (
	"sync"
	"time"
)

const (
	flowLifetime = 10 * time.Minute
	maxFlows     = 1000
)

// flow is one pending authorization request. It never leaves the server.
type flow struct {
	nonce    string
	verifier string
	issuer   string
	// sessionID is set when a signed-in user is linking their account.
	sessionID string
	expires   time.Time
}

// flows holds pending requests in memory; a restart only means signing in again.
type flows struct {
	mutex   sync.Mutex
	pending map[string]flow
}

func (f *flows) add(state string, value flow) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	now := time.Now()
	for key, entry := range f.pending {
		if now.After(entry.expires) {
			delete(f.pending, key)
		}
	}
	if len(f.pending) >= maxFlows {
		return failure("rate_limit", "Too many sign-ins are in progress. Please retry in a few minutes.")
	}
	value.expires = now.Add(flowLifetime)
	f.pending[state] = value

	return nil
}

// take returns a pending request once.
func (f *flows) take(state string) (flow, bool) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	value, found := f.pending[state]
	delete(f.pending, state)

	return value, found && time.Now().Before(value.expires)
}
