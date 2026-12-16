package domain

type MessageSendResult struct {
	Status            string
	ProviderMessageID string
	// SMS only: Dotgo's own id when its response carries one, and the segments sent.
	ProviderResponseID string
	Parts              int
}
