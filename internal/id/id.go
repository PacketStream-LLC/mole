// Package id generates mole's identifiers, random UUIDv4 strings, in one place so the
// scheme can change without touching call sites.
package id

import "github.com/google/uuid"

// New returns a fresh random UUIDv4 string.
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
