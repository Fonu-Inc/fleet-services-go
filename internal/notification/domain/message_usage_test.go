package domain

import (
	"context"
	"strings"
	"testing"
)

func TestSMSParts(t *testing.T) {
	cases := []struct {
		body string
		want int
	}{
		{"", 0},
		{strings.Repeat("a", 160), 1},
		{strings.Repeat("a", 161), 2},
		{strings.Repeat("a", 306), 2},
		{strings.Repeat("a", 307), 3},
		{strings.Repeat("{", 80), 1},
		{strings.Repeat("{", 81), 2},
		{strings.Repeat("₦", 70), 1},
		{strings.Repeat("₦", 71), 2},
		{strings.Repeat("a", 100) + "😀", 2},
	}
	for _, c := range cases {
		if got := SMSParts(c.body); got != c.want {
			t.Errorf("SMSParts(len %d) = %d, want %d", len(c.body), got, c.want)
		}
	}
}

func TestRecipientNetwork(t *testing.T) {
	cases := map[string]string{
		"08031234567":    "mtn",
		"+2347025123456": "mtn",
		"2348021234567":  "airtel",
		"0805 123 4567":  "glo",
		"09091234567":    "9mobile",
		"07021234567":    NetworkUnknown,
		"447700900123":   NetworkUnknown,
	}
	for input, want := range cases {
		if got := RecipientNetwork(input); got != want {
			t.Errorf("RecipientNetwork(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestMessageUsageRoundTripsThroughContext(t *testing.T) {
	ctx := WithMessageUsage(context.Background(), MessageUsage{Purpose: "otp", SubjectID: "app-1"})
	if got := MessageUsageFrom(ctx); got.Purpose != "otp" || got.SubjectID != "app-1" {
		t.Fatalf("unexpected usage %+v", got)
	}
	if got := MessageUsageFrom(context.Background()); got != (MessageUsage{}) {
		t.Fatalf("expected empty usage, got %+v", got)
	}
}
