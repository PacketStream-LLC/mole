// Package model contains the GORM-backed persistence models for the mole
// tower. Keeping them in a dedicated package lets both the tower and the
// ownership implementation share them without an import cycle.
//
// # Why string fields carry explicit sizes
//
// These models run on SQLite, PostgreSQL and MySQL/MariaDB. GORM's MySQL driver
// already sizes an INDEXED string to varchar(191) on its own, so the tags on indexed
// columns document that bound rather than create it. The tags that change behaviour
// are the ones on unindexed columns: those default to longtext, which costs an
// off-page allocation and cannot be indexed later without a migration.
//
// 191 is the recurring bound because MySQL limits an index key to 767 bytes on older
// row formats, and utf8mb4 costs four bytes per character: 767/4 = 191.
package model

import "time"

// Client is an edge agent. It signs in to the tower, may export local services
// as tunnels, and can connect to tunnels it owns. It is scoped to an owner; the
// OwnerID is supplied by the auth resolver and the tower never decides it.
//
// # Ephemeral clients
//
// An EPHEMERAL client only consumes. It exports nothing, so it has no target to
// protect and nothing to attach to a server, which is what makes it safe to hand out
// to a browser: the credential it carries can reach tunnels its owner already owns,
// and grants no way to publish a new one.
//
// Its lifetime is enforced here rather than by convention. A browser tab cannot be
// relied upon to announce that it closed -- the user closes the laptop, the network
// drops, the page navigates away -- so an ephemeral client holds a LEASE it must keep
// renewing. ExpiresAt is when the tower stops honouring it, and an expired row is
// reaped. Without that, one row would accumulate per page load, permanently, since an
// ordinary client's row is only ever removed by an explicit delete.
type Client struct {
	ID      string `gorm:"primaryKey;size:64"`
	OwnerID string `gorm:"index;size:191"`
	Name    string `gorm:"size:191"`
	// ReportedName is the name the client registers with, kept apart from Name so a
	// rename made through the API survives the client re-registering on every
	// reconnect: Renamed pins Name, and dropping the rename falls back to this.
	ReportedName string `gorm:"size:191"`
	Renamed      bool
	// Ephemeral marks a consume-only client. It cannot export tunnels and must hold a
	// live lease, so it is stored rather than inferred from ExpiresAt: "has a
	// deadline" and "may not export" are separate claims, and reading one off the
	// other would silently grant export rights to any row whose lease was cleared.
	Ephemeral bool `gorm:"index"`
	// ExpiresAt is when this client's lease lapses. NULL means no lease and no
	// expiry, which is every ordinary client -- a long-lived agent an operator
	// deletes deliberately. Indexed because the reaper's only query is over it.
	ExpiresAt *time.Time `gorm:"index"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Tunnels   []Tunnel `gorm:"foreignKey:ClientID"`
}

// Tunnel is a forwardable endpoint exported by a client. The Target is the
// client-local address and is never exposed to consumers.
//
// Mode selects how the bytes travel: "relayed" (the default) routes them through a
// server, which the exporting client holds an outbound session to; "direct" is
// peer-to-peer over WebRTC, where both peers dial out and ICE negotiates a path with no
// server in between, falling back to relayed when that cannot be negotiated. Neither
// mode dials the exporting client at an address -- a client never listens.
type Tunnel struct {
	ID       string `gorm:"primaryKey;size:64"`
	ClientID string `gorm:"index;uniqueIndex:idx_tunnel_client_name;size:64"`
	Name     string `gorm:"uniqueIndex:idx_tunnel_client_name;size:191"`
	Target   string `gorm:"size:255"`
	Mode     string `gorm:"size:32"`
	// ProxyProtocol is the PROXY protocol version ("v1", "v2") the target is sent, or
	// empty for none.
	ProxyProtocol string `gorm:"size:8;not null;default:''"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Server is a server agent: it can reach any tunnel the tower knows about, and carries
// the bytes for relayed tunnels. It is the only role that listens, so it is what both
// ends of a tunnel dial out to. A server is scoped to an owner.
type Server struct {
	ID          string `gorm:"primaryKey;size:64"`
	OwnerID     string `gorm:"index;size:191"`
	Name        string `gorm:"size:191"`
	Maintenance bool   `gorm:"not null;default:false"`
	// Ephemeral marks a server whose identity lasts one run: it registers fresh on
	// every start and removes its own row when it stops. LastSeenAt is when the tower
	// last saw it connected; one that has been gone longer than the tower's server
	// grace without deleting itself died, and its row is removed.
	Ephemeral  bool       `gorm:"index"`
	LastSeenAt *time.Time `gorm:"index"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// TrafficMinute is the relayed traffic one server carried for one session and leg in
// one minute. It is the standalone store for traffic statistics; a deployment at
// scale streams the same events to Kafka and ClickHouse instead and leaves this empty.
//
// Rows are keyed by (bucket, session, server, leg) and ACCUMULATE: every report for
// the same key adds to the row rather than inserting another, so a minute costs one
// row per session no matter how many reports it took.
//
// The bucket is Unix seconds at the start of the minute rather than a timestamp, so
// grouping into wider steps is integer arithmetic that SQLite, PostgreSQL and MySQL all
// evaluate the same way. Owner and consumer are stored as they were when the bytes
// moved, so deleting a client later does not reattribute its history.
type TrafficMinute struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	Bucket    int64  `gorm:"not null;uniqueIndex:idx_traffic_minute_key,priority:1;index:idx_traffic_owner_bucket,priority:2;index:idx_traffic_tunnel_bucket,priority:2;index:idx_traffic_consumer_owner_bucket,priority:2"`
	SessionID string `gorm:"not null;size:64;uniqueIndex:idx_traffic_minute_key,priority:2"`
	ServerID  string `gorm:"not null;size:64;uniqueIndex:idx_traffic_minute_key,priority:3"`
	Leg       string `gorm:"not null;size:16;uniqueIndex:idx_traffic_minute_key,priority:4"`
	TunnelID  string `gorm:"size:64;index:idx_traffic_tunnel_bucket,priority:1"`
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
}

// AllModels returns every model for AutoMigrate.
func AllModels() []any {
	return []any{
		&Client{},
		&Tunnel{},
		&Server{},
		&TrafficMinute{},
	}
}
