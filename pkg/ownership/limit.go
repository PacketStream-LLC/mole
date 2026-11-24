package ownership

import (
	"context"
	"errors"
)

// ErrLimitExceeded is returned (wrapped) by a Limiter when the owner may not hold
// another resource of the requested kind. The wrapping error's message is meant for
// the caller and says which limit was hit.
var ErrLimitExceeded = errors.New("resource limit exceeded")

// Limiter is an optional capability of a Store: it bounds how many resources of a
// kind one owner may hold.
//
// It is separate from Store because most deployments have no such limit, and the
// tower only consults it when the configured store implements it. The count itself
// lives with the store: a vendor store backed by an external service asks that
// service, so the limit is set centrally rather than in mole's configuration.
type Limiter interface {
	// CheckLimit reports whether ownerID may gain one more resource of kind. It
	// returns nil when allowed, an error wrapping ErrLimitExceeded when the limit is
	// reached, and any other error when the answer could not be obtained. Callers
	// must refuse the creation on any error (fail closed).
	CheckLimit(ctx context.Context, ownerID string, kind Kind) error
}
