package ids

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"time"
)

type Prefixed struct{}

func (Prefixed) New(prefix string) string {
	return New(prefix)
}

type Fixed string

func (f Fixed) New() string {
	return New(string(f))
}

// The random suffix keeps IDs minted in the same nanosecond from colliding.
func New(prefix string) string {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return prefix + "-" + strconv.FormatInt(time.Now().UnixNano(), 10) + hex.EncodeToString(suffix)
}
