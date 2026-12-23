//go:build !nobignum

package relay

import (
	"context"
	"crypto/ed25519"
)

const built = false // the talking is not in this build

// Ping: not in this build.
func Ping(ctx context.Context, dial DialFunc) error { return ErrUnavailable }

// Wake: not in this build.
func Wake(ctx context.Context, dial DialFunc, self, to string, toKey ed25519.PublicKey) error {
	return ErrUnavailable
}

// Register: not in this build.
func Register(ctx context.Context, dial DialFunc, platform, token string, sandbox bool) error {
	return ErrUnavailable
}

// Unregister: not in this build.
func Unregister(ctx context.Context, dial DialFunc) error { return ErrUnavailable }

// SetPart: no part in this build.
func SetPart(sealed, key string) error { return nil }
