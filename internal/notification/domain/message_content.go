package domain

import (
	"context"
	"strings"
)

const (
	ContentTypeText = "text"
	ContentTypeHTML = "html"
	// OTPMask replaces a one-time code wherever a message is stored.
	OTPMask = "••••••"
)

// NormalizeContentType keeps plain text the default for anything but "html".
func NormalizeContentType(contentType string) string {
	if strings.EqualFold(strings.TrimSpace(contentType), ContentTypeHTML) {
		return ContentTypeHTML
	}
	return ""
}

// MaskOTP returns content with every occurrence of the code replaced.
func MaskOTP(content, otp string) string {
	otp = strings.TrimSpace(otp)
	if otp == "" {
		return content
	}
	return strings.ReplaceAll(content, otp, OTPMask)
}

type contentTypeKey struct{}

// WithContentType tells the provider how to render this send; providers that
// have no notion of it ignore it.
func WithContentType(ctx context.Context, contentType string) context.Context {
	if contentType = NormalizeContentType(contentType); contentType == "" {
		return ctx
	}
	return context.WithValue(ctx, contentTypeKey{}, contentType)
}

func ContentTypeFrom(ctx context.Context) string {
	contentType, _ := ctx.Value(contentTypeKey{}).(string)
	return contentType
}
