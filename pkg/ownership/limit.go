package ownership

import (
	"context"
	"errors"
)

// ErrLimitExceeded is wrapped by a Limiter when the owner may not hold another
// resource of the kind. The wrapping error's message says which limit was hit.
var ErrLimitExceeded = errors.New("resource limit exceeded")

// Limiter is an optional capability of a Store that bounds how many resources of a
// kind one owner may hold. The count lives with the store, so a vendor store can ask
// its external service.
type Limiter interface {
	// CheckLimit returns nil when ownerID may gain one more resource of kind, an error
	// wrapping ErrLimitExceeded when the limit is reached, and any other error when the
	// answer could not be obtained. Callers must refuse the creation on any error.
	CheckLimit(ctx context.Context, ownerID string, kind Kind) error
}
