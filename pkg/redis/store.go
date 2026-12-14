package redis

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Store is a minimal RESP client that reuses idle connections, so hot write
// paths do not dial and AUTH on every command.
type Store struct {
	addr     string
	password string
	db       string
	timeout  time.Duration
	idle     chan *pooledConn
}

// NewStore returns a client for addr. An empty password skips AUTH.
func NewStore(addr, password, db string) *Store {
	return &Store{
		addr:     strings.TrimSpace(addr),
		password: password,
		db:       strings.TrimSpace(db),
		timeout:  3 * time.Second,
		idle:     make(chan *pooledConn, maxIdleConns),
	}
}

func (s *Store) Ping() error {
	reply, err := s.do("PING")
	if err != nil {
		return err
	}
	if message, ok := reply.(string); !ok || message != "PONG" {
		return fmt.Errorf("unexpected ping response %v", reply)
	}
	return nil
}

func (s *Store) Set(key string, value []byte) error {
	_, err := s.do("SET", key, string(value))
	return err
}

func (s *Store) SetEX(key string, value []byte, ttlSeconds int) error {
	_, err := s.do("SET", key, string(value), "EX", strconv.Itoa(ttlSeconds))
	return err
}

func (s *Store) SetNX(key string, value []byte, ttlSeconds int) (bool, error) {
	reply, err := s.do("SET", key, string(value), "EX", strconv.Itoa(ttlSeconds), "NX")
	if err != nil {
		return false, err
	}
	return reply != nil, nil
}

func (s *Store) Get(key string) ([]byte, bool, error) {
	reply, err := s.do("GET", key)
	return bulkValue("GET", reply, err)
}

// GetEX reads a value and pushes its expiry out to ttlSeconds from now.
func (s *Store) GetEX(key string, ttlSeconds int) ([]byte, bool, error) {
	reply, err := s.do("GETEX", key, "EX", strconv.Itoa(ttlSeconds))
	return bulkValue("GETEX", reply, err)
}

func (s *Store) Del(keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	_, err := s.do("DEL", keys...)
	return err
}

func (s *Store) SAdd(key string, members ...string) error {
	_, err := s.do("SADD", append([]string{key}, members...)...)
	return err
}

func (s *Store) SRem(key string, members ...string) error {
	_, err := s.do("SREM", append([]string{key}, members...)...)
	return err
}

func (s *Store) SMembers(key string) ([]string, error) {
	reply, err := s.do("SMEMBERS", key)
	if err != nil {
		return nil, err
	}
	if reply == nil {
		return []string{}, nil
	}
	items, err := arrayItems("SMEMBERS", reply, false)
	if err != nil {
		return nil, err
	}
	members := make([]string, len(items))
	for i, item := range items {
		members[i] = string(item)
	}
	return members, nil
}

// MGet returns nil entries for missing keys.
func (s *Store) MGet(keys ...string) ([][]byte, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	reply, err := s.do("MGET", keys...)
	if err != nil {
		return nil, err
	}
	if reply == nil {
		return make([][]byte, len(keys)), nil
	}
	return arrayItems("MGET", reply, true)
}

const pushCappedScript = `redis.call('LPUSH', KEYS[1], ARGV[1])
redis.call('LTRIM', KEYS[1], 0, tonumber(ARGV[2]) - 1)
return redis.call('EXPIRE', KEYS[1], ARGV[3])`

// PushCapped atomically pushes value to the head of a list, keeps the newest
// max entries and refreshes the expiry.
func (s *Store) PushCapped(key string, value []byte, max, ttlSeconds int) error {
	_, err := s.do("EVAL", pushCappedScript, "1", key, string(value), strconv.Itoa(max), strconv.Itoa(ttlSeconds))
	return err
}

// Range returns the first count entries of a list, head first.
func (s *Store) Range(key string, count int) ([][]byte, error) {
	reply, err := s.do("LRANGE", key, "0", strconv.Itoa(count-1))
	if err != nil || reply == nil {
		return nil, err
	}
	return arrayItems("LRANGE", reply, false)
}

// Pipeline runs commands on one connection and returns one reply per command.
func (s *Store) Pipeline(commands ...[]string) ([]any, error) {
	if len(commands) == 0 {
		return nil, nil
	}
	return s.withRetry(commands)
}

func (s *Store) do(command string, args ...string) (any, error) {
	replies, err := s.withRetry([][]string{append([]string{command}, args...)})
	if err != nil {
		return nil, err
	}
	return replies[0], nil
}

func bulkValue(command string, reply any, err error) ([]byte, bool, error) {
	if err != nil || reply == nil {
		return nil, false, err
	}
	value, ok := reply.(string)
	if !ok {
		return nil, false, fmt.Errorf("unexpected %s response type %T", command, reply)
	}
	return []byte(value), true, nil
}

func arrayItems(command string, reply any, allowNil bool) ([][]byte, error) {
	items, ok := reply.([]any)
	if !ok {
		return nil, fmt.Errorf("unexpected %s response type %T", command, reply)
	}
	out := make([][]byte, len(items))
	for i, item := range items {
		if item == nil && allowNil {
			continue
		}
		text, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("unexpected %s item type %T", command, item)
		}
		out[i] = []byte(text)
	}
	return out, nil
}
