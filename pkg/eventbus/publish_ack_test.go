package eventbus

import (
	"errors"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

type silentFuture struct{}

func (silentFuture) Ok() <-chan *nats.PubAck { return make(chan *nats.PubAck) }
func (silentFuture) Err() <-chan error       { return make(chan error) }
func (silentFuture) Msg() *nats.Msg          { return nil }

func TestAwaitAckGivesUpWhenNoAckArrives(t *testing.T) {
	previous := publishAckTimeout
	publishAckTimeout = 20 * time.Millisecond
	t.Cleanup(func() { publishAckTimeout = previous })

	if err := awaitAck(silentFuture{}); !errors.Is(err, nats.ErrTimeout) {
		t.Fatalf("awaitAck = %v, want ErrTimeout", err)
	}
}
