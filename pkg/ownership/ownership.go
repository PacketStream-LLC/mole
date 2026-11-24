// Package ownership defines the tower's ownership seam: the authority that
// decides which resources belong to which owner.
//
// Ownership is NOT authentication (that is the auth.Resolver, which returns a
// Principal carrying an OwnerID). It is the record of, and the query over, the
// resource -> owner relation.
//
// The default implementation (see gorm.go) keeps that relation in the tower's
// own database as owner_id columns, which is the right model for standalone and
// local deployments. A vendor deployment may instead REPLACE the whole store so
// the relation lives in an external authorization service: resources are
// registered there on creation and ownership questions are answered there. Both
// halves therefore belong to one interface -- a store that is asked "who owns
// this" must also be told "this now exists and belongs to that owner", or it
// could never answer.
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

// Kind identifies which resource an ownership record refers to. Implementations
// backed by a remote authorization service may need to know the resource type to
// route the call, so it is passed explicitly rather than inferred.
type Kind string

const (
	// KindClient is an edge agent id.
	KindClient Kind = "client"
	// KindServer is a server agent id.
	KindServer Kind = "server"
	// KindTunnel is a tunnel id.
	KindTunnel Kind = "tunnel"
)

// Resource is an owned resource as recorded by a Store. Parent, when set, names
// the resource this one derives its ownership from: a tunnel is owned through the
// client that exports it, so a tunnel's Parent is its client id. Implementations
// that cannot model a hierarchy may resolve the parent's owner at Register time
// and store it flat.
type Resource struct {
	Kind Kind
	ID   string
	// OwnerID is the owner this resource belongs to. Empty is invalid and
	// implementations must reject it: an unowned resource would otherwise be
	// reachable by any principal whose own owner id is also empty.
	OwnerID string
	// Parent is the resource this one inherits ownership from (optional).
	Parent *Resource
	// Name is a human-friendly label used for search filtering (optional).
	Name string
}

// Store is the authority over the resource -> owner relation.
//
// Every method takes a context and returns an error so an implementation backed
// by a remote service can report failures. Callers MUST treat a query error as a
// denial (fail closed) rather than as permission granted.
//
// A vendor implementation is expected to be the SAME service that authorizes
// principals, so that Register makes a resource known to it and IsOwnedBy can
// then answer for that resource.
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
