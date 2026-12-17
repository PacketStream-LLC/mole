// Package model contains the GORM-backed persistence models for the mole tower, shared
// by the tower and the ownership implementation.
//
// The models run on SQLite, PostgreSQL and MySQL/MariaDB. Unindexed string columns
// carry explicit sizes because MySQL would otherwise make them longtext. 191 is the
// bound for indexed ones: MySQL limits an index key to 767 bytes on older row formats
// and utf8mb4 costs four bytes per character.
package model

import "time"

// Client is an edge agent. It signs in to the tower, may export local services as
// tunnels, and can connect to tunnels it owns. The OwnerID is supplied by the auth
// resolver and the tower never decides it.
//
// An ephemeral client only consumes, which makes its credential safe to hand to a
// browser. It holds a lease it must keep renewing, because a browser tab cannot be
// relied on to say it closed. A row past ExpiresAt is reaped.
type Client struct {
	ID      string `gorm:"primaryKey;size:64"`
	OwnerID string `gorm:"index;size:191"`
	Name    string `gorm:"size:191"`
	// ReportedName is the name the client registers with. It is kept apart from Name so a
	// rename made through the API survives the client re-registering: Renamed pins Name,
	// and dropping the rename falls back to this.
	ReportedName string `gorm:"size:191"`
	Renamed      bool
	// Ephemeral marks a consume-only client. It is stored and not inferred from ExpiresAt,
	// so clearing a lease can never grant export rights.
	Ephemeral bool `gorm:"index"`
	// ExpiresAt is when this client's lease lapses. NULL means no lease, which is every
	// ordinary client. Indexed for the reaper's query.
	ExpiresAt *time.Time `gorm:"index"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Tunnels   []Tunnel `gorm:"foreignKey:ClientID"`
}

// Tunnel is a forwardable endpoint exported by a client. The Target is the client-local
// address and is never exposed to consumers.
//
// Mode is "direct" (the default), peer-to-peer over WebRTC with a fallback to relayed,
// or "relayed", where bytes go through a server.
type Tunnel struct {
	ID       string `gorm:"primaryKey;size:64"`
	ClientID string `gorm:"index;uniqueIndex:idx_tunnel_client_name;size:64"`
	Name     string `gorm:"uniqueIndex:idx_tunnel_client_name;size:191"`
	Target   string `gorm:"size:255"`
	Mode     string `gorm:"size:32"`
	// Protocol is "udp" for a tunnel that carries datagrams, or empty for TCP.
	Protocol string `gorm:"size:8;not null;default:''"`
	// ProxyProtocol is the PROXY protocol version ("v1", "v2") the target is sent, or
	// empty for none.
	ProxyProtocol string `gorm:"size:8;not null;default:''"`
	// DirectOnly refuses the relayed fallback of a "direct" tunnel.
	DirectOnly bool `gorm:"not null;default:false"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Server is a server agent: it can reach any tunnel the tower knows about and carries
// the bytes for relayed tunnels. A server is scoped to an owner.
type Server struct {
	ID          string `gorm:"primaryKey;size:64"`
	OwnerID     string `gorm:"index;size:191"`
	Name        string `gorm:"size:191"`
	Maintenance bool   `gorm:"not null;default:false"`
	// Ephemeral marks a server whose identity lasts one run: it registers fresh on every
	// start and removes its own row when it stops. LastSeenAt is when the tower last saw
	// it connected. A row gone longer than the tower's server grace is removed.
	Ephemeral  bool       `gorm:"index"`
	LastSeenAt *time.Time `gorm:"index"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// TrafficMinute is the relayed traffic one server carried for one session and leg in
// one minute, or the peer-to-peer traffic an exporting client reported for one session. Rows are keyed by (bucket, session, server, leg, tunnel) and every report for the
// same key adds to the row.
//
// The bucket is Unix seconds at the start of the minute, so grouping into wider steps
// is integer arithmetic that every engine evaluates the same way. Owner and consumer
// are stored as they were when the bytes moved, so deleting a client later does not
// reattribute its history.
type TrafficMinute struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	Bucket    int64  `gorm:"not null;uniqueIndex:idx_traffic_minute_row,priority:1;index:idx_traffic_owner_bucket,priority:2;index:idx_traffic_tunnel_bucket,priority:2;index:idx_traffic_consumer_owner_bucket,priority:2"`
	SessionID string `gorm:"not null;size:64;uniqueIndex:idx_traffic_minute_row,priority:2"`
	ServerID  string `gorm:"not null;size:64;uniqueIndex:idx_traffic_minute_row,priority:3"`
	Leg       string `gorm:"not null;size:16;uniqueIndex:idx_traffic_minute_row,priority:4"`
	// Path is "relayed" or "p2p". The default is what migrates rows from before
	// peer-to-peer was counted. It is not in the key: a p2p row has no ServerID.
	Path string `gorm:"not null;size:16;default:relayed"`
	// TunnelID is in the key because a p2p session id may be only the reporting client's
	// word, and a client can report only its own tunnels: it cannot reach another's row.
	TunnelID string `gorm:"size:64;uniqueIndex:idx_traffic_minute_row,priority:5;index:idx_traffic_tunnel_bucket,priority:1"`
	// ExporterClientID is the client exporting the tunnel; OwnerID is its owner.
	ExporterClientID string `gorm:"size:64"`
	OwnerID          string `gorm:"size:191;index:idx_traffic_owner_bucket,priority:1"`
	// ConsumerID is the agent that consumed the session, a client or a server, and
	// ConsumerOwnerID its owner. Both are empty when the tower could not attribute
	// the session, e.g. a report for a session brokered before the tower restarted.
	ConsumerID      string `gorm:"size:64"`
	ConsumerRole    string `gorm:"size:16"`
	ConsumerOwnerID string `gorm:"size:191;index:idx_traffic_consumer_owner_bucket,priority:1"`
	BytesUp         uint64 `gorm:"not null;default:0"`
	BytesDown       uint64 `gorm:"not null;default:0"`
	StreamsOpened   uint64 `gorm:"not null;default:0"`
	StreamsClosed   uint64 `gorm:"not null;default:0"`
	// SrcIP/SrcPort are where the consumer connected from and DstIP/DstPort the
	// server address it reached, on the consumer's segment; Protocol is tcp or udp.
	SrcIP    string `gorm:"size:45"`
	SrcPort  uint16
	DstIP    string `gorm:"size:45"`
	DstPort  uint16
	Protocol string `gorm:"size:8"`
	// StreamsDenied counts refused consumer streams; DenyReason is the latest reason.
	StreamsDenied uint64 `gorm:"not null;default:0"`
	DenyReason    string `gorm:"size:255"`
	// Rating is "zero" for relayed traffic its owner is not billed for, or empty. It is
	// not in the key: a session has one rating for its whole life.
	Rating string `gorm:"not null;size:16;default:''"`
}

// ZeroRating exempts the relayed traffic of one client, server or user from its owner's
// budgets. An admin sets it; see tower.zeroRated for what each kind covers.
type ZeroRating struct {
	Kind string `gorm:"primaryKey;size:16"`
	// SubjectID is a client or server id, or the user id the auth provider gives an account.
	SubjectID string `gorm:"primaryKey;size:191"`
	Note      string `gorm:"size:255"`
	CreatedBy string `gorm:"size:191"`
	CreatedAt time.Time
}

// AllModels returns every model for AutoMigrate.
func AllModels() []any {
	return []any{
		&Client{},
		&Tunnel{},
		&Server{},
		&TrafficMinute{},
		&ZeroRating{},
	}
}
