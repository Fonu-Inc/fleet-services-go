package application

import (
	"strconv"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

func platformFailureCode(status whatsAppWebhookStatus) string {
	for _, item := range status.Errors {
		switch metaErrorCode(item["code"]) {
		case 131047:
			return ErrorCodeWindowLocked
		case 131026:
			return ErrorCodeInvalidNumber
		case 130472, 131049, 131050:
			return ErrorCodeUndeliverable
		}
	}
	return ErrorCodeSendFailed
}

func metaErrorCode(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case string:
		code, _ := strconv.Atoi(typed)
		return code
	}
	return 0
}

func sendFailurePayload(cause error) map[string]any {
	apiErr, ok := domain.AsWhatsAppAPIError(cause)
	if !ok {
		return errorPayload(ErrorCodeSendFailed, "")
	}
	switch apiErr.Code {
	case 131047:
		return errorPayload(ErrorCodeWindowLocked, "")
	case 131026:
		return errorPayload(ErrorCodeInvalidNumber, "")
	case 130472, 131049, 131050:
		return errorPayload(ErrorCodeUndeliverable, "")
	}
	return errorPayload(ErrorCodeSendFailed, apiErr.PlainMessage())
}
