package redis

import (
	"context"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/timofey/newsroom/internal/application/ports"
)

type Client struct {
	rdb *goredis.Client
}

func NewClient(ctx context.Context, url string) (*Client, error) {
	opts, err := goredis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	rdb := goredis.NewClient(opts)
	if err := rdb.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return &Client{rdb: rdb}, nil
}

func (c *Client) Close() error {
	return c.rdb.Close()
}

func (c *Client) Ping(ctx context.Context) error {
	return c.rdb.Ping(ctx).Err()
}

type IdempotencyStore struct {
	client *Client
}

func NewIdempotencyStore(client *Client) *IdempotencyStore {
	return &IdempotencyStore{client: client}
}

func (s *IdempotencyStore) key(service, idempotencyKey string) string {
	return fmt.Sprintf("idempotency:%s:%s", service, idempotencyKey)
}

func (s *IdempotencyStore) Exists(ctx context.Context, service, key string) (bool, error) {
	n, err := s.client.rdb.Exists(ctx, s.key(service, key)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *IdempotencyStore) Set(ctx context.Context, service, key string, ttl time.Duration) error {
	return s.client.rdb.Set(ctx, s.key(service, key), "1", ttl).Err()
}

var _ ports.IdempotencyStore = (*IdempotencyStore)(nil)

type TransientTextStore struct {
	client *Client
}

func NewTransientTextStore(client *Client) *TransientTextStore {
	return &TransientTextStore{client: client}
}

func (s *TransientTextStore) key(contentHash string) string {
	return fmt.Sprintf("signal:text:%s", contentHash)
}

func (s *TransientTextStore) Store(ctx context.Context, contentHash, text string, ttl time.Duration) error {
	return s.client.rdb.Set(ctx, s.key(contentHash), text, ttl).Err()
}

func (s *TransientTextStore) Get(ctx context.Context, contentHash string) (string, error) {
	val, err := s.client.rdb.Get(ctx, s.key(contentHash)).Result()
	if err == goredis.Nil {
		return "", nil
	}
	return val, err
}

func (s *TransientTextStore) Delete(ctx context.Context, contentHash string) error {
	return s.client.rdb.Del(ctx, s.key(contentHash)).Err()
}

var _ ports.TransientTextStore = (*TransientTextStore)(nil)
