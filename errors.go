package rateshield

import (
	"errors"

	"github.com/bshome19/rateshield/store"
)

var (
	// ErrInvalidKey is returned when an empty or invalid key is provided.
	ErrInvalidKey = errors.New("invalid rate limit key")

	// ErrInvalidConfig is returned when the limiter configuration is invalid.
	ErrInvalidConfig = errors.New("invalid rate limiter configuration")

	// ErrInvalidCost is returned when a request cost below 1 is requested.
	ErrInvalidCost = store.ErrInvalidCost
)
