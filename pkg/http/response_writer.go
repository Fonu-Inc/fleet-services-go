package httpx

import (
	"bufio"
	"errors"
	"net"
	"net/http"
)

// passThroughWriter keeps flushing and WebSocket upgrades working through a wrapper.
type passThroughWriter struct {
	http.ResponseWriter
}

func (p passThroughWriter) Unwrap() http.ResponseWriter {
	return p.ResponseWriter
}

func (p passThroughWriter) Flush() {
	if flusher, ok := p.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (p passThroughWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := p.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response does not support hijacking")
	}
	return hijacker.Hijack()
}

// statusRecorder captures the status but never the body, which can echo request input.
type statusRecorder struct {
	passThroughWriter
	status      int
	wroteHeader bool
}

func newStatusRecorder(w http.ResponseWriter) *statusRecorder {
	return &statusRecorder{passThroughWriter: passThroughWriter{w}}
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader {
		s.status = code
		s.wroteHeader = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if !s.wroteHeader {
		s.status = http.StatusOK
		s.wroteHeader = true
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) statusOrOK() int {
	if s.status == 0 {
		return http.StatusOK
	}
	return s.status
}
