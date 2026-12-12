package domain

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"strings"
)

// MaxAttachmentBytes keeps a base64-encoded event well under the 1 MB NATS payload limit.
const MaxAttachmentBytes = 700 * 1024

var ErrAttachmentsTooLarge = fmt.Errorf("attachments exceed %d bytes", MaxAttachmentBytes)

type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// ParseAttachments reads data.attachments, a list of {filename, content_type, content_base64}.
func ParseAttachments(raw any) ([]Attachment, error) {
	if raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, errors.New("attachments must be a list")
	}
	attachments := make([]Attachment, 0, len(items))
	for i, item := range items {
		fields, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("attachment %d is not an object", i)
		}
		filename, _ := fields["filename"].(string)
		contentType, _ := fields["content_type"].(string)
		encoded, _ := fields["content_base64"].(string)
		filename = strings.TrimSpace(filename)
		if filename == "" || strings.ContainsAny(filename, "\r\n\"") {
			return nil, fmt.Errorf("attachment %d has an invalid filename", i)
		}
		if _, _, err := mime.ParseMediaType(contentType); err != nil {
			return nil, fmt.Errorf("attachment %d has an invalid content type", i)
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(data) == 0 {
			return nil, fmt.Errorf("attachment %d is not valid base64", i)
		}
		attachments = append(attachments, Attachment{Filename: filename, ContentType: contentType, Data: data})
	}
	if err := ValidateAttachments(attachments); err != nil {
		return nil, err
	}
	return attachments, nil
}

func ValidateAttachments(attachments []Attachment) error {
	total := 0
	for _, attachment := range attachments {
		total += len(attachment.Data)
	}
	if total > MaxAttachmentBytes {
		return ErrAttachmentsTooLarge
	}
	return nil
}

// AttachmentsDigest hashes the attachments as sent on the wire. Empty means none,
// so a signature over an event without attachments is unchanged.
func AttachmentsDigest(raw any) string {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return ""
	}
	hash := sha256.New()
	for _, item := range items {
		fields, _ := item.(map[string]any)
		for _, key := range []string{"filename", "content_type", "content_base64"} {
			value, _ := fields[key].(string)
			hash.Write([]byte(value))
			hash.Write([]byte{0x1f})
		}
		hash.Write([]byte{0x1e})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

type attachmentsKey struct{}

func WithAttachments(ctx context.Context, attachments []Attachment) context.Context {
	if len(attachments) == 0 {
		return ctx
	}
	return context.WithValue(ctx, attachmentsKey{}, attachments)
}

func AttachmentsFrom(ctx context.Context) []Attachment {
	attachments, _ := ctx.Value(attachmentsKey{}).([]Attachment)
	return attachments
}
