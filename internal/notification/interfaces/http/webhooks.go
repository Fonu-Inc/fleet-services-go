package notificationhttp

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

func (h *Handler) whatsAppWebhook(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.verifyWhatsAppWebhook(w, r)
	case http.MethodPost:
		h.handleWhatsAppWebhook(w, r)
	default:
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) verifyWhatsAppWebhook(w http.ResponseWriter, r *http.Request) {
	if h.whatsAppWebhookVerifyToken == "" {
		httpx.WriteError(w, http.StatusInternalServerError, "whatsapp webhook verify token is not configured")
		return
	}

	mode := strings.TrimSpace(r.URL.Query().Get("hub.mode"))
	verifyToken := strings.TrimSpace(r.URL.Query().Get("hub.verify_token"))
	challenge := strings.TrimSpace(r.URL.Query().Get("hub.challenge"))
	if mode != "subscribe" || challenge == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid webhook verification request")
		return
	}
	if subtle.ConstantTimeCompare([]byte(verifyToken), []byte(h.whatsAppWebhookVerifyToken)) != 1 {
		httpx.WriteError(w, http.StatusForbidden, "invalid webhook verify token")
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)      // contract:raw webhook challenge
	_, _ = w.Write([]byte(challenge)) // contract:raw webhook challenge
}

const whatsAppSignatureHeader = "X-Hub-Signature-256"

func (h *Handler) whatsAppSignatureValid(header string, body []byte) bool {
	// An unset secret refuses every delivery rather than accepting every one.
	if h.whatsAppAppSecret == "" {
		return false
	}

	const prefix = "sha256="
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	provided, err := hex.DecodeString(strings.TrimPrefix(header, prefix))
	if err != nil {
		return false
	}

	mac := hmac.New(sha256.New, []byte(h.whatsAppAppSecret))
	mac.Write(body)
	return hmac.Equal(provided, mac.Sum(nil))
}

func (h *Handler) handleWhatsAppWebhook(w http.ResponseWriter, r *http.Request) {
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// Read the raw body first: the signature covers these exact bytes.
	if !h.whatsAppSignatureValid(r.Header.Get(whatsAppSignatureHeader), payload) {
		httpx.WriteError(w, http.StatusUnauthorized, "invalid webhook signature")
		return
	}
	if !json.Valid(payload) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	processed, err := h.handleWhatsAppWebhookUseCase.Execute(r.Context(), application.HandleWhatsAppWebhookCommand{Payload: payload})
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "received", map[string]any{"processed": processed})
}

func (h *Handler) WithSMSReceipts(useCase *application.HandleSMSDeliveryReceiptUseCase, token string) *Handler {
	h.handleSMSReceiptUseCase = useCase
	h.smsWebhookToken = strings.TrimSpace(token)
	return h
}

const maxSMSWebhookBytes = 1 << 20

func (h *Handler) smsWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !h.smsWebhookTokenValid(r.URL.Query().Get("token")) {
		httpx.WriteError(w, http.StatusUnauthorized, "invalid webhook token")
		return
	}
	if h.handleSMSReceiptUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "sms delivery receipts are not configured")
		return
	}

	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSMSWebhookBytes))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	receipts, ok := parseSMSReceipts(payload)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	processed := 0
	for _, receipt := range receipts {
		matched, err := h.handleSMSReceiptUseCase.Execute(r.Context(), receipt)
		slog.Info("sms_receipt", "id", receipt.ID, "status", receipt.Status, "error_reason", receipt.ErrorReason, "matched", matched)
		if err != nil {
			httpx.WriteError(w, http.StatusBadGateway, err.Error())
			return
		}
		if matched {
			processed++
		}
	}

	// A receipt for a message we did not send is still a 200, or Dotgo retries forever.
	httpx.WriteSuccess(w, http.StatusOK, "received", map[string]any{"processed": processed})
}

func (h *Handler) smsWebhookTokenValid(provided string) bool {
	if h.smsWebhookToken == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(h.smsWebhookToken)) == 1
}

func parseSMSReceipts(payload []byte) ([]application.SMSDeliveryReceipt, bool) {
	var decoded any
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, false
	}
	if text, isText := decoded.(string); isText {
		return parseSMSReceipts([]byte(text))
	}

	var items []any
	switch value := decoded.(type) {
	case map[string]any:
		items = []any{value}
	case []any:
		items = value
	default:
		return nil, false
	}

	receipts := make([]application.SMSDeliveryReceipt, 0, len(items))
	for _, item := range items {
		fields, isObject := item.(map[string]any)
		if !isObject {
			continue
		}
		receipts = append(receipts, application.SMSDeliveryReceipt{
			ID:          receiptText(fields["id"]),
			Status:      receiptText(fields["status"]),
			ErrorReason: receiptText(fields["error_reason"]),
		})
	}
	return receipts, true
}

func receiptText(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}
