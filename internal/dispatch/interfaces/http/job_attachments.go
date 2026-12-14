package dispatchhttp

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/domain"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

const maxAttachmentRequestBytes = 5 * 1024 * 1024

type addJobAttachmentRequest struct {
	Name          string `json:"name"`
	ContentType   string `json:"content_type,omitempty"`
	ContentBase64 string `json:"content_base64"`
}

type jobAttachmentContent struct {
	domain.JobAttachment
	ContentBase64 string `json:"content_base64"`
}

func (h *Handler) addJobAttachment(w http.ResponseWriter, r *http.Request, jobID string) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	if h.jobAttachmentUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "job attachments are not configured")
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}

	httpx.LimitBody(w, r, maxAttachmentRequestBytes)
	req, ok := decodeRequest[addJobAttachmentRequest](w, r)
	if !ok {
		return
	}
	data, err := base64.StdEncoding.DecodeString(req.ContentBase64)
	if err != nil || strings.TrimSpace(req.Name) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "name and base64 content are required")
		return
	}

	job, err := h.jobAttachmentUseCase.Add(r.Context(), application.AddJobAttachmentCommand{
		TenantID: tenantID, JobID: jobID, Name: req.Name, ContentType: req.ContentType, Data: data,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusCreated, job)
}

func (h *Handler) openJobAttachment(w http.ResponseWriter, r *http.Request, jobID, attachmentID string) {
	if !allowMethods(w, r, http.MethodGet) {
		return
	}
	if h.jobAttachmentUseCase == nil || attachmentID == "" {
		httpx.WriteError(w, http.StatusNotFound, application.ErrAttachmentNotFound.Error())
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}

	opened, err := h.jobAttachmentUseCase.Open(r.Context(), application.OpenJobAttachmentQuery{TenantID: tenantID, JobID: jobID, AttachmentID: attachmentID})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, jobAttachmentContent{
		JobAttachment: opened.Attachment,
		ContentBase64: base64.StdEncoding.EncodeToString(opened.Data),
	})
}
