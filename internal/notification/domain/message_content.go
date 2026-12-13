package domain

import (
	"context"
	"errors"
	"fmt"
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

// WithheldBody replaces the body of a message whose links must not be stored.
const WithheldBody = "[body withheld: it may hold a sign-in, reset or payment link]"

// WithholdBody keeps only the first line, the email subject, of content.
func WithholdBody(content string) string {
	subject, _, _ := strings.Cut(content, "\n")
	return strings.TrimSpace(subject) + "\n\n" + WithheldBody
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

type imageLinkKey struct{}

// WithImageLink asks a WhatsApp send to go out as this image with the content
// as its caption. Other channels ignore it.
func WithImageLink(ctx context.Context, link string) context.Context {
	if link = strings.TrimSpace(link); link == "" {
		return ctx
	}
	return context.WithValue(ctx, imageLinkKey{}, link)
}

func ImageLinkFrom(ctx context.Context) string {
	link, _ := ctx.Value(imageLinkKey{}).(string)
	return link
}

// ErrProviderNotConfigured matches a send that failed because the channel has
// no provider set up, as opposed to the provider refusing it.
var ErrProviderNotConfigured = errors.New("provider is not configured")

type notConfiguredError struct{ message string }

func (e notConfiguredError) Error() string        { return e.message }
func (e notConfiguredError) Is(target error) bool { return target == ErrProviderNotConfigured }

func NotConfigured(format string, args ...any) error {
	return notConfiguredError{message: fmt.Sprintf(format, args...)}
}

// NormalizeSMSRecipient strips formatting, turns a local Nigerian 0… number
// into 234…, and adds 234 to a bare 10-digit number.
func NormalizeSMSRecipient(value string) string {
	var digits strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	normalized := digits.String()
	if strings.HasPrefix(normalized, "0") {
		return "234" + normalized[1:]
	}
	if !strings.HasPrefix(normalized, "234") && len(normalized) == 10 {
		return "234" + normalized
	}
	return normalized
}
