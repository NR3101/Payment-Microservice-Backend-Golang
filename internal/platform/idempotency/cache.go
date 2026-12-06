package idempotency

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

const cacheTTL = time.Hour

// cachedResponse represents the structure of a cached idempotency response. It includes the fingerprint of the request, the HTTP status code, and the response body. This structure is used to store and retrieve idempotent responses from a Redis cache.
type cachedResponse struct {
	Fingerprint []byte `json:"fingerprint"`
	Status      int    `json:"status"`
	Body        []byte `json:"body"`
}

// cacheKey generates a unique cache key for the given idempotency key.
func cacheKey(k Key) string {
	return "idempotency:" + k.Scope + ":" + k.Value
}

// cached retrieves a cached response for the given idempotency key from the Redis cache. If the cache is unavailable or the entry is not found, it returns an empty response and no error. If the cached entry is found but has a different fingerprint than the provided key, it returns an ErrKeyRefused error. If a valid cached response is found, it returns the response with the Replayed flag set to true.
func (s *Store) cached(ctx context.Context, k Key) (Response, error) {
	if s.cache == nil {
		return Response{}, nil
	}
	data, err := s.cache.Get(ctx, cacheKey(k)).Bytes()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			slog.WarnContext(ctx, "idempotency cache unavailable, using postgres", "err", err)
		}
		return Response{}, nil
	}
	var c cachedResponse
	if err := json.Unmarshal(data, &c); err != nil {
		slog.WarnContext(ctx, "idempotency cache: bad entry", "key", cacheKey(k), "err", err)
		return Response{}, nil
	}
	if !bytes.Equal(c.Fingerprint, k.Fingerprint) {
		return Response{}, ErrKeyRefused
	}
	return Response{Status: c.Status, Body: c.Body, Replayed: true}, nil
}

// remember stores the response for the given idempotency key in the Redis cache. It marshals the response into JSON format and sets it in the cache with a defined TTL. If the cache is unavailable or an error occurs during caching, it logs a warning message but does not return an error, allowing the application to continue functioning without caching.
func (s *Store) remember(ctx context.Context, k Key, resp Response) {
	if s.cache == nil {
		return
	}
	data, err := json.Marshal(cachedResponse{
		Fingerprint: k.Fingerprint,
		Status:      resp.Status,
		Body:        resp.Body,
	})
	if err == nil {
		err = s.cache.Set(ctx, cacheKey(k), data, cacheTTL).Err()
	}
	if err != nil {
		slog.WarnContext(ctx, "idempotency cache unavailable, response not cached", "err", err)
	}
}
