package redis

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"
	"time"
)

const maxIdleConns = 128

type pooledConn struct {
	conn   net.Conn
	reader *bufio.Reader
}

// withRetry retries once on a dead socket: after a Redis restart every pooled
// connection is stale and would otherwise fail until the pool drained.
func (s *Store) withRetry(commands [][]string) ([]any, error) {
	replies, err := s.run(commands)
	if err == nil || !retryableConnErr(err) {
		return replies, err
	}
	s.dropIdle()
	return s.run(commands)
}

func (s *Store) run(commands [][]string) ([]any, error) {
	if s.addr == "" {
		return nil, errors.New("redis address is required")
	}
	pc, err := s.acquire()
	if err != nil {
		return nil, err
	}
	healthy := false
	defer func() { s.release(pc, healthy) }()

	for _, command := range commands {
		if len(command) == 0 {
			return nil, errors.New("empty redis command")
		}
		if err := writeCommand(pc.conn, command[0], command[1:]...); err != nil {
			return nil, err
		}
	}
	replies := make([]any, len(commands))
	for i := range commands {
		if replies[i], err = readReply(pc.reader); err != nil {
			return nil, err
		}
	}
	healthy = true
	return replies, nil
}

func retryableConnErr(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "use of closed network connection")
}

func (s *Store) dropIdle() {
	for {
		select {
		case pc := <-s.idle:
			_ = pc.conn.Close()
		default:
			return
		}
	}
}

func (s *Store) acquire() (*pooledConn, error) {
	select {
	case pc := <-s.idle:
		if err := pc.conn.SetDeadline(time.Now().Add(s.timeout)); err != nil {
			_ = pc.conn.Close()
			return s.dial()
		}
		return pc, nil
	default:
		return s.dial()
	}
}

// release closes a connection whose reply stream may be out of step, and any beyond the idle cap.
func (s *Store) release(pc *pooledConn, healthy bool) {
	if healthy {
		select {
		case s.idle <- pc:
			return
		default:
		}
	}
	_ = pc.conn.Close()
}

func (s *Store) dial() (*pooledConn, error) {
	conn, err := net.DialTimeout("tcp", s.addr, s.timeout)
	if err != nil {
		return nil, fmt.Errorf("dial redis: %w", err)
	}
	pc := &pooledConn{conn: conn, reader: bufio.NewReader(conn)}
	if err := s.handshake(pc); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return pc, nil
}

func (s *Store) handshake(pc *pooledConn) error {
	if err := pc.conn.SetDeadline(time.Now().Add(s.timeout)); err != nil {
		return fmt.Errorf("set redis deadline: %w", err)
	}
	if s.password != "" {
		if err := roundTrip(pc, "AUTH", s.password); err != nil {
			return fmt.Errorf("redis auth: %w", err)
		}
	}
	if s.db != "" && s.db != "0" {
		if err := roundTrip(pc, "SELECT", s.db); err != nil {
			return fmt.Errorf("redis select db %s: %w", s.db, err)
		}
	}
	return nil
}

func roundTrip(pc *pooledConn, command string, args ...string) error {
	if err := writeCommand(pc.conn, command, args...); err != nil {
		return err
	}
	_, err := readReply(pc.reader)
	return err
}
