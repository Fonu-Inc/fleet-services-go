package application

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const whatsAppConversationWindow = 24 * time.Hour

var (
	ErrWhatsAppConversationNotFound   = errors.New("whatsapp conversation not found")
	ErrWhatsAppConversationLocked     = errors.New("conversation is locked until the driver replies to a template message")
	ErrWhatsAppMessageRequired        = errors.New("message is required")
	ErrWhatsAppMediaTypeRequired      = errors.New("media type is required")
	ErrWhatsAppMediaTypeUnsupported   = errors.New("media type must be one of: image, video, audio, document")
	ErrWhatsAppMediaValueRequired     = errors.New("media_id or media_link is required")
	ErrWhatsAppConversationIDRequired = errors.New("conversation id is required")
)

func normalizeConversationPhone(recipient string) string {
	normalized := strings.TrimSpace(recipient)
	normalized = strings.TrimPrefix(normalized, "whatsapp:")
	replacer := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "")
	normalized = replacer.Replace(normalized)
	return strings.TrimPrefix(normalized, "+")
}

func buildConversationPreview(messageType, text, templateName, caption string) string {
	trimmedText := strings.TrimSpace(text)
	trimmedCaption := strings.TrimSpace(caption)
	switch strings.ToLower(strings.TrimSpace(messageType)) {
	case "text", "button", "interactive":
		if trimmedText != "" {
			return truncatePreview(trimmedText)
		}
	case "template":
		if strings.TrimSpace(templateName) != "" {
			return truncatePreview("Template: " + strings.TrimSpace(templateName))
		}
		return "Template"
	case "image", "video", "audio", "document":
		prefix := "[" + strings.ToLower(strings.TrimSpace(messageType)) + "]"
		if trimmedCaption != "" {
			return truncatePreview(prefix + " " + trimmedCaption)
		}
		return prefix
	}
	if trimmedText != "" {
		return truncatePreview(trimmedText)
	}
	return truncatePreview(strings.TrimSpace(messageType))
}

func truncatePreview(value string) string {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) <= 140 {
		return trimmed
	}
	cut := 137
	for cut > 0 && !utf8.RuneStart(trimmed[cut]) {
		cut--
	}
	return trimmed[:cut] + "..."
}

func cloneAnyMap(value map[string]any) map[string]any {
	if len(value) == 0 {
		return map[string]any{}
	}
	cloned := make(map[string]any, len(value))
	for key, item := range value {
		cloned[key] = item
	}
	return cloned
}

func timePointer(value time.Time) *time.Time {
	utc := value.UTC()
	return &utc
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func mergeAnyMap(base, overlay map[string]any) map[string]any {
	if len(base) == 0 && len(overlay) == 0 {
		return map[string]any{}
	}
	merged := cloneAnyMap(base)
	for key, value := range overlay {
		merged[key] = value
	}
	return merged
}

func cloneAnySliceOfMaps(values []map[string]any) []map[string]any {
	if len(values) == 0 {
		return nil
	}
	cloned := make([]map[string]any, 0, len(values))
	for _, item := range values {
		cloned = append(cloned, cloneAnyMap(item))
	}
	return cloned
}
