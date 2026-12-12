package domain

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
)

func rawAttachment(filename, contentType string, data []byte) map[string]any {
	return map[string]any{"filename": filename, "content_type": contentType, "content_base64": base64.StdEncoding.EncodeToString(data)}
}

func TestParseAttachments(t *testing.T) {
	got, err := ParseAttachments([]any{rawAttachment("Invoice-1.pdf", "application/pdf", []byte("%PDF"))})
	if err != nil || len(got) != 1 || string(got[0].Data) != "%PDF" || got[0].ContentType != "application/pdf" {
		t.Fatalf("parse: %+v %v", got, err)
	}
	if got, err := ParseAttachments(nil); err != nil || got != nil {
		t.Fatalf("nil: %+v %v", got, err)
	}
}

func TestParseAttachmentsRefusesBadInput(t *testing.T) {
	half := make([]byte, MaxAttachmentBytes/2+1)
	cases := map[string]any{
		"not a list":    "x",
		"bad filename":  []any{rawAttachment("a\r\nBcc: x", "application/pdf", []byte("x"))},
		"bad type":      []any{rawAttachment("a.pdf", "", []byte("x"))},
		"bad base64":    []any{map[string]any{"filename": "a.pdf", "content_type": "application/pdf", "content_base64": "%%%"}},
		"too large":     []any{rawAttachment("a.pdf", "application/pdf", make([]byte, MaxAttachmentBytes+1))},
		"too large sum": []any{rawAttachment("a.pdf", "application/pdf", half), rawAttachment("b.pdf", "application/pdf", half)},
	}
	for name, raw := range cases {
		if _, err := ParseAttachments(raw); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, err := ParseAttachments(cases["too large"]); !errors.Is(err, ErrAttachmentsTooLarge) {
		t.Fatalf("expected ErrAttachmentsTooLarge, got %v", err)
	}
}

func TestAttachmentsContext(t *testing.T) {
	ctx := WithAttachments(context.Background(), []Attachment{{Filename: "a.pdf"}})
	if len(AttachmentsFrom(ctx)) != 1 || AttachmentsFrom(context.Background()) != nil {
		t.Fatal("attachments did not ride the context")
	}
}
