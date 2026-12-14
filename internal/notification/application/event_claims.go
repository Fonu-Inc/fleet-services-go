package application

import (
	"context"
	"time"
)

const eventClaimTTL = 30 * 24 * time.Hour

type EventClaimStore interface {
	Claim(ctx context.Context, key string, ttl time.Duration) (bool, error)
	Release(ctx context.Context, key string) error
}

func sendOnce(ctx context.Context, claims EventClaimStore, key string, send func() error) (bool, error) {
	claimed, err := claims.Claim(ctx, key, eventClaimTTL)
	if err != nil || !claimed {
		return false, err
	}
	if sendErr := send(); sendErr != nil {
		warnOnError("event_claim_release_failed", claims.Release(ctx, key))
		return false, sendErr
	}
	return true, nil
}
