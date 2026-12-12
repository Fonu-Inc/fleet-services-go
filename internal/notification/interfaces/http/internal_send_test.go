package notificationhttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInternalSendHidesFromAnyoneButAuth(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/notify/internal/send", strings.NewReader(`{"channel":"sms","to":"1","body":"x"}`))
	res := httptest.NewRecorder()
	(&Handler{}).internalSend(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("expected 404 without a service caller, got %d", res.Code)
	}
}
