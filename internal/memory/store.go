package memory

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Store persists agent memory in Redis — past runs, context, and learned facts.
type Store struct {
	rdb *redis.Client
}

func NewStore(addr string) (*Store, error) {
	rdb := redis.NewClient(&redis.Options{
		Addr: addr,
	})
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		return nil, fmt.Errorf("redis connect: %w", err)
	}
	return &Store{rdb: rdb}, nil
}

// Store saves an agent's input→output pair for future context retrieval.
func (s *Store) Store(ctx context.Context, agentID, input, output string) error {
	key := fmt.Sprintf("agent:%s:memory", agentID)
	entry := fmt.Sprintf("[%s] Q: %s\nA: %s", time.Now().Format("2006-01-02 15:04"), input, output)
	// Keep last 20 memory entries per agent
	s.rdb.LPush(ctx, key, entry)
	s.rdb.LTrim(ctx, key, 0, 19)
	s.rdb.Expire(ctx, key, 7*24*time.Hour)
	return nil
}

// Retrieve fetches recent memory context relevant to the current input.
func (s *Store) Retrieve(ctx context.Context, agentID, _ string) (string, error) {
	key := fmt.Sprintf("agent:%s:memory", agentID)
	entries, err := s.rdb.LRange(ctx, key, 0, 4).Result() // last 5 interactions
	if err != nil || len(entries) == 0 {
		return "", nil
	}
	result := ""
	for _, e := range entries {
		result += e + "\n---\n"
	}
	return result, nil
}

func (s *Store) Close() {
	s.rdb.Close()
}
