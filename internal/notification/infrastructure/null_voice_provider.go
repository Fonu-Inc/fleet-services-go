package infrastructure

import (
	"context"

	"github.com/truckmoov/services-go/internal/notification/application"
)

var _ application.VoiceProvider = NullVoiceProvider{}

type NullVoiceProvider struct{}

func (NullVoiceProvider) Name() string { return "none" }

func (NullVoiceProvider) Configured() bool { return false }

func (NullVoiceProvider) InitiateCall(context.Context, application.VoiceCallRequest) (string, error) {
	return "", application.ErrVoiceNotConfigured
}
