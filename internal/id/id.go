// Package id centralizes identifier generation for mole.
//
// Every identifier returned here is currently a random UUIDv4 string, matching
// the historical behavior of scattered uuid.NewString() calls. Routing all id
// creation through this package makes it trivial to change the underlying
// scheme later (for example, to add a prefix or switch to a sortable id)
// without touching every call site.
//
// The semantic helpers (NewClientID, NewServerID, ...) all delegate to New
// today. They exist purely to document intent at the call site where the kind
// of entity is known.
package id

import "github.com/google/uuid"

// New returns a fresh random UUIDv4 string. It is the general replacement for
// uuid.NewString().
func New() string {
	return uuid.NewString()
}

// NewClientID returns a new identifier for a client.
func NewClientID() string {
	return New()
}

// NewServerID returns a new identifier for a server.
func NewServerID() string {
	return New()
}

// NewTunnelID returns a new identifier for a tunnel.
func NewTunnelID() string {
	return New()
}

// NewSessionID returns a new identifier for a broker session.
func NewSessionID() string {
	return New()
}

// NewTicket returns a new single-use broker ticket.
func NewTicket() string {
	return New()
}
