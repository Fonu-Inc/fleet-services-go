package dispatchhttp

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type errorStatus struct {
	target error
	status int
	// hideCause answers with the sentinel's own text, so a wrapped fleet error never reaches the client.
	hideCause bool
}

var errorStatuses = []errorStatus{
	{target: application.ErrDriverNotFound, status: http.StatusNotFound, hideCause: true},
	{target: application.ErrVehicleNotFound, status: http.StatusNotFound, hideCause: true},
	{target: application.ErrVehicleMaintenanceBlocked, status: http.StatusConflict},
	{target: application.ErrFleetUnavailable, status: http.StatusServiceUnavailable, hideCause: true},

	{target: application.ErrJobNotFound, status: http.StatusNotFound},
	{target: application.ErrDriverStatusRequestNotFound, status: http.StatusNotFound},
	{target: application.ErrAttachmentNotFound, status: http.StatusNotFound},
	{target: application.ErrJobOfferNotFound, status: http.StatusNotFound},
	{target: application.ErrRelationshipNotFound, status: http.StatusNotFound},
	{target: application.ErrSubDispatchJobNotFound, status: http.StatusNotFound},
	{target: application.ErrSettlementNotFound, status: http.StatusNotFound},

	{target: application.ErrNotYourOffer, status: http.StatusForbidden},
	{target: application.ErrRelationshipNotYours, status: http.StatusForbidden},
	{target: application.ErrSettlementNotYours, status: http.StatusForbidden},
	{target: application.ErrInvitedEmailMismatch, status: http.StatusForbidden},
	{target: application.ErrSubDispatchRelationshipNotActive, status: http.StatusForbidden},

	{target: application.ErrJobChanged, status: http.StatusConflict},
	{target: application.ErrJobInstructionStatusNotSendable, status: http.StatusConflict},
	{target: application.ErrJobInstructionDriverMismatch, status: http.StatusConflict},
	{target: application.ErrJobInstructionJobNotAssigned, status: http.StatusConflict},
	{target: application.ErrJobInstructionAssignedPhoneRequired, status: http.StatusConflict},
	{target: application.ErrJobInstructionRecipientMismatch, status: http.StatusConflict},
	{target: application.ErrOverActiveJobCap, status: http.StatusConflict},
	{target: application.ErrPendingOfferExists, status: http.StatusConflict},
	{target: application.ErrJobOfferChanged, status: http.StatusConflict},
	{target: application.ErrRelationshipAlreadyExists, status: http.StatusConflict},
	{target: application.ErrOperatorHasActiveJobs, status: http.StatusConflict},
	{target: application.ErrRatingAlreadyExists, status: http.StatusConflict},
	{target: application.ErrJobNotDelivered, status: http.StatusConflict},
	{target: application.ErrSettlementChanged, status: http.StatusConflict},

	{target: application.ErrAttachmentTooLarge, status: http.StatusRequestEntityTooLarge},
	{target: application.ErrAttachmentEmpty, status: http.StatusBadRequest},
	{target: application.ErrTooManyAttachments, status: http.StatusBadRequest},
	{target: application.ErrJobInstructionJobIDRequired, status: http.StatusBadRequest},
	{target: application.ErrJobInstructionDriverIDRequired, status: http.StatusBadRequest},
	{target: application.ErrJobInstructionTemplateNameRequired, status: http.StatusBadRequest},
	{target: application.ErrJobInstructionDriverNameRequired, status: http.StatusBadRequest},
	{target: application.ErrJobInstructionCargoRequired, status: http.StatusBadRequest},
}

// writeUseCaseError answers a use case error with its mapped status, or fallback when it has none.
func writeUseCaseError(w http.ResponseWriter, err error, fallback int) {
	for _, mapping := range errorStatuses {
		if !errors.Is(err, mapping.target) {
			continue
		}
		message := err.Error()
		if mapping.hideCause {
			message = mapping.target.Error()
		}
		if mapping.status >= http.StatusInternalServerError {
			slog.Error("dispatch_dependency_failed", "error", err)
		}
		httpx.WriteError(w, mapping.status, message)
		return
	}
	httpx.WriteError(w, fallback, err.Error())
}

func writeBadRequestError(w http.ResponseWriter, err error) {
	writeUseCaseError(w, err, http.StatusBadRequest)
}
