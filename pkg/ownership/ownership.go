// Package ownership defines the authority over which resources belong to which
// owner. It is separate from authentication, which is auth.Resolver. A vendor
// deployment may replace the store with an external authorization service, so
// recording and querying ownership belong to one interface.
package ownership

import "context"

// SearchParams narrows a listing of owned resources.
type SearchParams struct {
	// Query is a free-text filter applied to resource names (optional).
	Query string
	// Limit bounds the number of results; zero means no limit.
	Limit int
	// Offset skips results for pagination.
	Offset int
}

// Kind names the resource type of an ownership record. It is passed explicitly
// because a store backed by a remote service may need it to route the call.
type Kind string

const (
	KindClient Kind = "client"
	KindServer Kind = "server"
	KindTunnel Kind = "tunnel"
)

// Resource is an owned resource as recorded by a Store. A tunnel is owned through
// the client that exports it, so its Parent is that client. A store that cannot
// model a hierarchy may resolve the parent's owner at Register time.
type Resource struct {
	Kind Kind
	ID   string
	// OwnerID must not be empty: an unowned resource would be reachable by any principal
	// whose owner id is also empty.
	OwnerID string
	// Parent is the resource this one inherits ownership from (optional).
	Parent *Resource
	// Name is a human-friendly label used for search filtering (optional).
	Name string
}

// Store is the authority over which resource belongs to which owner. Callers must
// treat a query error as a denial. A vendor implementation should be the same
// service that authorizes principals, so Register makes a resource known to it.
type Store interface {
	// Register records that a resource exists and belongs to an owner. It must be
	// idempotent: re-registering the same id replaces the previous record.
	Register(ctx context.Context, r Resource) error

	// Unregister removes the ownership records for the given resources. Removing
	// a resource that is not recorded is not an error.
	Unregister(ctx context.Context, kind Kind, resourceIDs ...string) error

	// IsOwnedBy reports whether the resource belongs to ownerID.
	IsOwnedBy(ctx context.Context, ownerID string, kind Kind, resourceID string) (bool, error)

	// ListOwnedClients returns the client ids owned by ownerID.
	ListOwnedClients(ctx context.Context, ownerID string, q SearchParams) ([]string, error)
}
