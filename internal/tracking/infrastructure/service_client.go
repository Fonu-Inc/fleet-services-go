package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/truckmoov/services-go/pkg/identity"
)

const maxServiceResponseBytes = 16 * 1024 * 1024

type serviceGetter struct {
	caller *identity.Caller
	client *http.Client
}

func newServiceGetter(caller *identity.Caller, timeout time.Duration) serviceGetter {
	return serviceGetter{caller: caller, client: &http.Client{Timeout: timeout}}
}

type statusError struct {
	callee string
	status int
}

func (e *statusError) Error() string { return fmt.Sprintf("%s answered %d", e.callee, e.status) }

func (c serviceGetter) get(ctx context.Context, endpoint, callee string, out any) error {
	return c.getActing(ctx, endpoint, callee, identity.ActingFor{}, out)
}

func (c serviceGetter) getActing(ctx context.Context, endpoint, callee string, acting identity.ActingFor, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("build %s request: %w", callee, err)
	}
	if !c.caller.Authorize(req, callee, acting) {
		return fmt.Errorf("cannot identify this service to %s", callee)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("call %s: %w", callee, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return &statusError{callee: callee, status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxServiceResponseBytes))
	if err != nil {
		return fmt.Errorf("read %s response: %w", callee, err)
	}
	if err := decodeEnveloped(body, out); err != nil {
		return fmt.Errorf("decode %s response: %w", callee, err)
	}
	return nil
}

// decodeEnveloped accepts both the {data: ...} envelope and a bare body.
func decodeEnveloped(body []byte, out any) error {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return err
	}
	if len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		return json.Unmarshal(envelope.Data, out)
	}
	return json.Unmarshal(body, out)
}

func trimURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}
