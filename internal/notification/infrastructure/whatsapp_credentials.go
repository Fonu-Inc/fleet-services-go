package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

func resolveWhatsAppCredentials(
	ctx context.Context,
	accounts whatsAppAccountRepository,
	cipher whatsAppTokenCipher,
	tenantID string,
	accountID func(domain.WhatsAppAccount) string,
	legacyID, legacyToken string,
) (string, string, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID != "" && accounts != nil {
		account, ok, err := accounts.FindAccountByTenantID(ctx, tenantID)
		if err != nil {
			return "", "", fmt.Errorf("load whatsapp account: %w", err)
		}
		if ok {
			if cipher == nil {
				return "", "", errors.New("whatsapp account cipher is not configured")
			}
			accessToken, err := cipher.Decrypt(account.EncryptedAccessToken, account.AccessTokenIV)
			if err != nil {
				return "", "", fmt.Errorf("decrypt whatsapp access token: %w", err)
			}
			id, accessToken := strings.TrimSpace(accountID(account)), strings.TrimSpace(accessToken)
			if id == "" || accessToken == "" {
				return "", "", errors.New("whatsapp account is incomplete for this tenant")
			}
			return id, accessToken, nil
		}
	}
	if legacyToken != "" && legacyID != "" {
		return legacyID, legacyToken, nil
	}
	return "", "", errors.New("whatsapp account is not connected for this tenant")
}
