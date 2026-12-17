package cachex

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/samber/hot"
	"github.com/stretchr/testify/require"
)

func TestGetManyReturnsExistingMemoryBindings(t *testing.T) {
	cache := NewHybridCache(HybridCacheConfig[int]{
		Namespace: Namespace("test-batch"),
		Memory: func() *hot.HotCache[string, int] {
			return hot.NewHotCache[string, int](hot.LRU, 10).Build()
		},
	})
	require.NoError(t, cache.SetWithTTL("a", 9, time.Minute))
	require.NoError(t, cache.SetWithTTL("b", 7, time.Minute))
	values, err := cache.GetMany(context.Background(), []string{"a", "missing", "b"})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"a": 9, "b": 7}, values)
}

func TestGetManySharesOneRedisDeadline(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() { _ = serverConn.Close() })
	go func() { _, _ = io.Copy(io.Discard, serverConn) }()

	client := redis.NewClient(&redis.Options{
		MaxRetries: -1,
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			return clientConn, nil
		},
	})
	t.Cleanup(func() { _ = client.Close() })
	cache := NewHybridCache(HybridCacheConfig[int]{
		Namespace: Namespace("test-batch"), Redis: client, RedisCodec: IntCodec{},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := cache.GetMany(ctx, []string{"first", "second", "third"})
	require.Error(t, err)
	require.Less(t, time.Since(started), 500*time.Millisecond)
}
