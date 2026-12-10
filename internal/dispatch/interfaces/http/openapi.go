package dispatchhttp

import (
	"net/http"

	httpx "github.com/truckmoov/services-go/pkg/http"
)

const swaggerUIHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>Dispatch Service API Docs</title>
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css" />
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    const basePath = window.location.pathname.replace(/\/+$/, "");
    const specUrl = basePath + "/openapi.json";
    window.ui = SwaggerUIBundle({
      url: specUrl,
      dom_id: "#swagger-ui",
      deepLinking: true,
      displayRequestDuration: true,
      defaultModelsExpandDepth: 1
    });
  </script>
</body>
</html>`

func (h *Handler) docsUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	httpx.WriteHTML(w, swaggerUIHTML)
}

func (h *Handler) docsOpenAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	httpx.WriteDocument(w, dispatchOpenAPISpec())
}

func dispatchOpenAPISpec() map[string]any {
	jobIDParameter := map[string]any{
		"name":     "jobId",
		"in":       "path",
		"required": true,
		"schema": map[string]any{
			"type": "string",
		},
	}
	requestIDParameter := map[string]any{
		"name":     "requestId",
		"in":       "path",
		"required": true,
		"schema": map[string]any{
			"type": "string",
		},
	}
	return httpx.ApplyContract(map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       "Dispatch Service API",
			"version":     "0.1.0",
			"description": "Dispatch lifecycle API for Epic D (job creation, assignment, execution, POD, timeline).",
		},
		"servers": []map[string]any{
			{"url": "/"},
		},
		"tags": []map[string]any{
			{"name": "dispatch", "description": "Dispatch service endpoints"},
		},
		"paths": map[string]any{
			"/dispatch/health": map[string]any{
				"get": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Health check",
					"operationId": "dispatchHealth",
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Service is healthy",
						},
					},
				},
			},
			"/dispatch/routes/optimize": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Optimize a multi-stop route across jobs",
					"operationId": "optimizeRoute",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/OptimizeRouteRequest"},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Optimized route plan",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/RoutePlan"},
								},
							},
						},
					},
				},
			},
			"/dispatch/routes/preview": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Truck route through points in the order given",
					"operationId": "previewRoute",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/RoutePointsRequest"},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Route shape, distance and duration",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/RoutePreview"},
								},
							},
						},
						"422": map[string]any{"description": "No road route joins the points"},
					},
				},
			},
			"/dispatch/routes/matrix": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Truck distance and time between every pair of points",
					"operationId": "routeMatrix",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/RoutePointsRequest"},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Distances and durations between every pair",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/RouteMatrix"},
								},
							},
						},
						"422": map[string]any{"description": "No road route joins the points"},
					},
				},
			},
			"/dispatch/jobs/status": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Publish job status event (legacy compatibility)",
					"operationId": "publishJobStatusLegacy",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/LegacyStatusRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"202": map[string]any{
							"description": "Status event published",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/EventPublishedResponse",
									},
								},
							},
						},
						"400": map[string]any{
							"description": "Validation error",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/summary": map[string]any{
				"get": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Job counts by status for the Dispatch Center",
					"operationId": "jobStatusSummary",
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Job status counts",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/JobStatusSummaryResponse"},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs": map[string]any{
				"get": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "List jobs",
					"operationId": "listJobs",
					"description": "Returns dispatch jobs for the authenticated tenant. Supports simple filtering for the Dispatch Center page.",
					"parameters": []map[string]any{
						{"name": "status", "in": "query", "description": "A raw status, or an aggregate: pending = created; in_progress = en-route, arrived, loaded; completed = delivered. Assigned jobs are only under assigned.", "schema": map[string]any{"type": "string", "enum": []string{"all", "pending", "created", "assigned", "in_progress", "en-route", "arrived", "loaded", "completed", "delivered", "cancelled"}}},
						{"name": "query", "in": "query", "schema": map[string]any{"type": "string"}},
						{"name": "driver_id", "in": "query", "schema": map[string]any{"type": "string"}},
						{"name": "vehicle_id", "in": "query", "schema": map[string]any{"type": "string"}},
						{"name": "weight_from", "in": "query", "description": "Minimum cargo weight in kg", "schema": map[string]any{"type": "number"}},
						{"name": "weight_to", "in": "query", "description": "Maximum cargo weight in kg", "schema": map[string]any{"type": "number"}},
						{"name": "amount_from", "in": "query", "description": "Minimum quoted amount (NGN)", "schema": map[string]any{"type": "number"}},
						{"name": "amount_to", "in": "query", "description": "Maximum quoted amount (NGN)", "schema": map[string]any{"type": "number"}},
						{"name": "deadline", "in": "query", "description": "Only jobs whose deadline falls on this date (YYYY-MM-DD)", "schema": map[string]any{"type": "string", "format": "date"}},
						{"name": "created_from", "in": "query", "description": "Only jobs created at or after this RFC 3339 time", "schema": map[string]any{"type": "string", "format": "date-time"}},
						{"name": "created_to", "in": "query", "description": "Only jobs created before this RFC 3339 time", "schema": map[string]any{"type": "string", "format": "date-time"}},
						{"name": "deadline_from", "in": "query", "description": "Only jobs whose deadline is at or after this instant (RFC3339)", "schema": map[string]any{"type": "string", "format": "date-time"}},
						{"name": "deadline_to", "in": "query", "description": "Only jobs whose deadline is at or before this instant (RFC3339)", "schema": map[string]any{"type": "string", "format": "date-time"}},
						{"name": "page", "in": "query", "description": "1-based page number", "schema": map[string]any{"type": "integer", "minimum": 1, "default": 1}},
						{"name": "limit", "in": "query", "description": "Page size", "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20}},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Jobs list",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobListResponse",
									},
								},
							},
						},
						"400": map[string]any{
							"description": "Validation error",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
								},
							},
						},
					},
				},
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Create job from the dispatch UI payload",
					"operationId": "createJob",
					"description": "Accepts the original Dispatch Center create-dispatch modal payload. The older richer flat payload and nested pickup/dropoff payload are still accepted for backward compatibility. The caller is recorded as created_by; an owner operator limited to their own vehicles also sees every job they created.",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/CreateJobRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"201": map[string]any{
							"description": "Job created",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
						"400": map[string]any{
							"description": "Validation error",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
						"409": map[string]any{
							"description": "A job with the supplied job_id already exists",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/ErrorResponse",
									},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}": map[string]any{
				"get": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Get job details",
					"operationId": "getJob",
					"parameters":  []any{jobIDParameter},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Job details",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
						"404": map[string]any{
							"description": "Job not found",
						},
					},
				},
				"patch": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Edit job details (pickup/dropoff/stops/cargo/amount/deadline/weight)",
					"operationId": "updateJobDetails",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/UpdateJobDetailsRequest"},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Job details updated",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/JobResponse"},
								},
							},
						},
						"400": map[string]any{"description": "Validation error"},
						"404": map[string]any{"description": "Job not found"},
					},
				},
				"put": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Edit job details (alias of PATCH, also partial)",
					"operationId": "replaceJobDetails",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/UpdateJobDetailsRequest"},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Job details updated",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/JobResponse"},
								},
							},
						},
						"400": map[string]any{"description": "Validation error"},
						"404": map[string]any{"description": "Job not found"},
					},
				},
				"delete": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Delete a job",
					"operationId": "deleteJob",
					"parameters":  []any{jobIDParameter},
					"responses": map[string]any{
						"200": map[string]any{"description": "Job deleted"},
						"404": map[string]any{"description": "Job not found"},
					},
				},
			},
			"/dispatch/jobs/{jobId}/scheduling": map[string]any{
				"patch": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Update job priority/time windows",
					"operationId": "updateJobScheduling",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/UpdateJobSchedulingRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Job scheduling updated",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
						"400": map[string]any{
							"description": "Validation error",
						},
						"404": map[string]any{
							"description": "Job not found",
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/assign": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Assign or reassign a job to driver/vehicle",
					"operationId": "assignJob",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/AssignJobRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Job assigned",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
						"404": map[string]any{
							"description": "Job, driver or vehicle not found. A driver_id or vehicle_id fleet does not know in the job's tenant is refused before anything is saved or sent.",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
								},
							},
						},
						"503": map[string]any{
							"description": "Fleet could not be reached to confirm the driver or vehicle; nothing is assigned.",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/cancel": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Cancel a job with a reason",
					"operationId": "cancelJob",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/CancelJobRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Job cancelled",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/acknowledge": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Driver acknowledges job instruction",
					"operationId": "acknowledgeJob",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/AcknowledgeJobRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Acknowledged",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/status": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Update driver job status",
					"operationId": "updateJobStatus",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/UpdateJobStatusRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Status updated",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/send-whatsapp-instruction": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Send WhatsApp job instruction to driver",
					"description": "Allowed only while the job is in assigned status, and only for the driver currently assigned to the job.",
					"operationId": "sendWhatsAppInstruction",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/SendJobInstructionRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Driver instruction sent",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
						"400": map[string]any{
							"description": "Validation error",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
								},
							},
						},
						"404": map[string]any{
							"description": "Job not found",
						},
						"502": map[string]any{
							"description": "Notification delivery failed",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/driver-status-requests": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Record a driver-reported status request",
					"description": "Creates a pending driver status request from a recognized WhatsApp keyword reply. This does not update the job status until a dispatcher confirms it.",
					"operationId": "createDriverStatusRequest",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/CreateDriverStatusRequestRequest"},
							},
						},
					},
					"responses": map[string]any{
						"201": map[string]any{
							"description": "Pending driver status request created",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/DriverStatusRequestActionResponse"},
								},
							},
						},
						"400": map[string]any{
							"description": "Validation error",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
								},
							},
						},
						"404": map[string]any{"description": "Job not found"},
						"409": map[string]any{
							"description": "Status request conflicts with the current job state",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/driver-status-requests/{requestId}/confirm": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Confirm a driver-reported status request",
					"description": "Dispatcher-capable roles confirm the pending request, and only then is the actual job status updated.",
					"operationId": "confirmDriverStatusRequest",
					"parameters":  []any{jobIDParameter, requestIDParameter},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Driver status request confirmed and job status updated",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/DriverStatusRequestActionResponse"},
								},
							},
						},
						"404": map[string]any{"description": "Job or driver status request not found"},
						"409": map[string]any{
							"description": "Confirmation conflicts with the current job state",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/driver-instruction-outcome": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Record whether the driver instruction reached the driver",
					"description": "Called by the notification service after it tries to message the driver. Writes a sent, failed or not-sent entry on the job timeline. Refused when the driver is no longer the assigned one.",
					"operationId": "recordDriverInstructionOutcome",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/DriverInstructionOutcomeRequest"},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Outcome recorded",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/JobResponse"},
								},
							},
						},
						"400": map[string]any{"description": "Validation error"},
						"404": map[string]any{"description": "Job not found"},
						"409": map[string]any{"description": "The driver is no longer assigned to the job"},
					},
				},
			},
			"/dispatch/jobs/{jobId}/resend-instruction": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Message the assigned driver again",
					"description": "Queues the driver instruction again, for when the first attempt failed or could not be sent. Allowed only while the job is assigned. The result is written to the timeline by the notification service.",
					"operationId": "resendDriverInstruction",
					"parameters":  []any{jobIDParameter},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Instruction queued",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/JobResponse"},
								},
							},
						},
						"404": map[string]any{"description": "Job not found"},
						"409": map[string]any{"description": "The job is not assigned to a driver"},
					},
				},
			},
			"/dispatch/jobs/{jobId}/attachments": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Attach a file to a job",
					"description": "At most 10 files per job, 3 MB each.",
					"operationId": "addJobAttachment",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{"$ref": "#/components/schemas/AddJobAttachmentRequest"},
							},
						},
					},
					"responses": map[string]any{
						"201": map[string]any{
							"description": "Attachment added",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/JobResponse"},
								},
							},
						},
						"400": map[string]any{"description": "Validation error"},
						"404": map[string]any{"description": "Job not found"},
						"413": map[string]any{"description": "File is larger than 3 MB"},
					},
				},
			},
			"/dispatch/jobs/{jobId}/attachments/{attachmentId}": map[string]any{
				"get": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Download a job attachment",
					"operationId": "getJobAttachment",
					"parameters":  []any{jobIDParameter, map[string]any{"name": "attachmentId", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Attachment with its content",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{"$ref": "#/components/schemas/JobAttachmentContent"},
								},
							},
						},
						"404": map[string]any{"description": "Job or attachment not found"},
					},
				},
			},
			"/dispatch/jobs/{jobId}/timeline": map[string]any{
				"get": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Get job timeline",
					"operationId": "getJobTimeline",
					"parameters":  []any{jobIDParameter},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Timeline response",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobTimelineResponse",
									},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/pod-attachments": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Add proof-of-delivery attachment",
					"operationId": "addJobPODAttachment",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/AddPODAttachmentRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "POD attachment added",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
					},
				},
			},
			"/dispatch/jobs/{jobId}/notes": map[string]any{
				"post": map[string]any{
					"tags":        []string{"dispatch"},
					"summary":     "Add dispatcher note to a job",
					"operationId": "addJobNote",
					"parameters":  []any{jobIDParameter},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"$ref": "#/components/schemas/AddJobNoteRequest",
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Note added",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"$ref": "#/components/schemas/JobResponse",
									},
								},
							},
						},
					},
				},
			},
		},
		"components": map[string]any{
			"schemas": map[string]any{
				"Stop": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"address":       map[string]any{"type": "string"},
						"contact_name":  map[string]any{"type": "string"},
						"contact_phone": map[string]any{"type": "string"},
						"latitude":      map[string]any{"type": "number"},
						"longitude":     map[string]any{"type": "number"},
						"notes":         map[string]any{"type": "string"},
						"company_name":  map[string]any{"type": "string"},
						"date":          map[string]any{"type": "string", "description": "Planned date at this stop, YYYY-MM-DD."},
						"time_from":     map[string]any{"type": "string", "description": "Window start, HH:MM."},
						"time_to":       map[string]any{"type": "string", "description": "Window end, HH:MM."},
						"kind": map[string]any{
							"type":        "string",
							"enum":        []string{"pickup", "delivery"},
							"description": "In-between stops only: a pickup or a delivery. Absent for a plain drop-by; other values are dropped.",
						},
						"group": map[string]any{
							"type":        "string",
							"description": "In-between stops only: pairs one pickup with one delivery, which route optimisation keeps after it.",
						},
					},
					"required": []string{"address"},
				},
				"JobCargo": map[string]any{
					"type":        "object",
					"description": "What the job wizard collects beyond the core cargo fields. When sent on update it replaces the stored cargo details.",
					"properties": map[string]any{
						"category":         map[string]any{"type": "string"},
						"packages_count":   map[string]any{"type": "integer"},
						"unit":             map[string]any{"type": "string"},
						"value_ngn":        map[string]any{"type": "number"},
						"dimensions":       map[string]any{"type": "object", "properties": map[string]any{"length_cm": map[string]any{"type": "number"}, "width_cm": map[string]any{"type": "number"}, "height_cm": map[string]any{"type": "number"}}},
						"special_handling": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"equipment":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
				},
				"JobAttachment": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":           map[string]any{"type": "string"},
						"name":         map[string]any{"type": "string"},
						"content_type": map[string]any{"type": "string"},
						"size_bytes":   map[string]any{"type": "integer"},
						"uploaded_at":  map[string]any{"type": "string", "format": "date-time"},
					},
				},
				"JobAttachmentContent": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":             map[string]any{"type": "string"},
						"name":           map[string]any{"type": "string"},
						"content_type":   map[string]any{"type": "string"},
						"size_bytes":     map[string]any{"type": "integer"},
						"uploaded_at":    map[string]any{"type": "string", "format": "date-time"},
						"content_base64": map[string]any{"type": "string"},
					},
				},
				"AddJobAttachmentRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name":           map[string]any{"type": "string"},
						"content_type":   map[string]any{"type": "string"},
						"content_base64": map[string]any{"type": "string", "description": "File content, at most 3 MB before encoding."},
					},
					"required": []string{"name", "content_base64"},
				},
				"DriverInstructionOutcomeRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"driver_id": map[string]any{"type": "string"},
						"outcome":   map[string]any{"type": "string", "enum": []string{"sent", "failed", "not_sent"}},
						"channel":   map[string]any{"type": "string"},
						"reason":    map[string]any{"type": "string"},
					},
					"required": []string{"driver_id", "outcome"},
				},
				"JobTimeWindow": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"pickup_start":  map[string]any{"type": "string", "format": "date-time"},
						"pickup_end":    map[string]any{"type": "string", "format": "date-time"},
						"dropoff_start": map[string]any{"type": "string", "format": "date-time"},
						"dropoff_end":   map[string]any{"type": "string", "format": "date-time"},
					},
				},
				"UpdateJobDetailsRequest": map[string]any{
					"type":        "object",
					"description": "Partial update: only the fields sent change, the rest keep their current values. stops, when sent, replaces the whole list. Send deadline as an empty string to clear it.",
					"properties": map[string]any{
						"pickup":                map[string]any{"$ref": "#/components/schemas/Stop"},
						"dropoff":               map[string]any{"$ref": "#/components/schemas/Stop"},
						"stops":                 map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Stop"}},
						"cargo_type":            map[string]any{"type": "string"},
						"cargo_description":     map[string]any{"type": "string"},
						"amount":                map[string]any{"type": "number"},
						"deadline":              map[string]any{"type": "string", "format": "date-time"},
						"load_weight_kg":        map[string]any{"type": "number"},
						"load_volume_m3":        map[string]any{"type": "number"},
						"cargo":                 map[string]any{"$ref": "#/components/schemas/JobCargo"},
						"required_vehicle_type": map[string]any{"type": "string"},
					},
				},
				"CreateJobRequest": map[string]any{
					"type":        "object",
					"description": "Preferred request shape for the original Dispatch Center modal, with legacy field aliases still supported.",
					"properties": map[string]any{
						"job_id":                    map[string]any{"type": "string", "description": "Optional internal job identifier. The service generates one when omitted."},
						"reference":                 map[string]any{"type": "string", "description": "Business-visible job reference shown in the UI."},
						"vehicleId":                 map[string]any{"type": "string", "description": "Selected vehicle from the create-dispatch modal."},
						"vehicle_id":                map[string]any{"type": "string", "description": "Legacy alias for vehicleId."},
						"driverId":                  map[string]any{"type": "string", "description": "Optional driver selected in the create-dispatch modal."},
						"driver_id":                 map[string]any{"type": "string", "description": "Legacy alias for driverId."},
						"driverPhone":               map[string]any{"type": "string", "description": "Optional WhatsApp phone for the selected driver. Persisted when the job is created already assigned."},
						"driver_phone":              map[string]any{"type": "string", "description": "Legacy alias for driverPhone."},
						"pickupLocation":            map[string]any{"type": "string"},
						"pickupAddress":             map[string]any{"type": "string"},
						"pickupLat":                 map[string]any{"type": "number"},
						"pickupLng":                 map[string]any{"type": "number"},
						"deliveryLocation":          map[string]any{"type": "string"},
						"deliveryAddress":           map[string]any{"type": "string"},
						"deliveryLat":               map[string]any{"type": "number"},
						"deliveryLng":               map[string]any{"type": "number"},
						"cargoType":                 map[string]any{"type": "string"},
						"cargoWeight":               map[string]any{"type": "number", "description": "Cargo weight in kg. Alias for load_weight_kg, which wins when both are sent."},
						"cargoDescription":          map[string]any{"type": "string"},
						"notes":                     map[string]any{"type": "string"},
						"additionalNotes":           map[string]any{"type": "string", "description": "Legacy alias for notes."},
						"amount":                    map[string]any{"type": "number", "description": "Quoted amount in NGN."},
						"deadline":                  map[string]any{"type": "string", "format": "date-time", "description": "Accepts RFC3339 and HTML datetime-local values."},
						"required_vehicle_type":     map[string]any{"type": "string"},
						"load_weight_kg":            map[string]any{"type": "number"},
						"load_volume_m3":            map[string]any{"type": "number"},
						"estimated_service_minutes": map[string]any{"type": "integer"},
						"priority":                  map[string]any{"type": "string", "enum": []string{"low", "normal", "high", "urgent"}},
						"time_window":               map[string]any{"$ref": "#/components/schemas/JobTimeWindow"},
						"pickup":                    map[string]any{"$ref": "#/components/schemas/Stop"},
						"dropoff":                   map[string]any{"$ref": "#/components/schemas/Stop"},
						"cargo":                     map[string]any{"$ref": "#/components/schemas/JobCargo"},
					},
					"required": []string{"pickupLocation", "deliveryLocation"},
				},
				"RouteLocation": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"label":     map[string]any{"type": "string"},
						"address":   map[string]any{"type": "string"},
						"latitude":  map[string]any{"type": "number"},
						"longitude": map[string]any{"type": "number"},
					},
					"required": []string{"latitude", "longitude"},
				},
				"VehicleProfile": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"vehicle_id":         map[string]any{"type": "string"},
						"vehicle_type":       map[string]any{"type": "string"},
						"capacity_weight_kg": map[string]any{"type": "number"},
						"capacity_volume_m3": map[string]any{"type": "number"},
						"average_speed_kph":  map[string]any{"type": "number"},
					},
				},
				"DriverShift": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"start": map[string]any{"type": "string", "format": "date-time"},
						"end":   map[string]any{"type": "string", "format": "date-time"},
					},
				},
				"RoutePointsRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"points": map[string]any{
							"type":        "array",
							"minItems":    2,
							"description": "At most 20 points for a preview, 12 for a matrix.",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"latitude":  map[string]any{"type": "number"},
									"longitude": map[string]any{"type": "number"},
								},
								"required": []string{"latitude", "longitude"},
							},
						},
						"alternatives": map[string]any{
							"type":        "integer",
							"minimum":     0,
							"maximum":     2,
							"description": "Preview only: how many other routes to add, built leg by leg. Values above 2 count as 2.",
						},
					},
					"required": []string{"points"},
				},
				"RoutePreview": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"shapes":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "One encoded polyline per leg."},
						"shape_encoding":   map[string]any{"type": "string", "enum": []string{"polyline6"}},
						"distance_km":      map[string]any{"type": "number"},
						"duration_seconds": map[string]any{"type": "integer"},
						"alternatives": map[string]any{
							"type":        "array",
							"description": "Other routes through the same points in the same order; absent when none was asked for or found.",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"shapes":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
									"distance_km":      map[string]any{"type": "number"},
									"duration_seconds": map[string]any{"type": "integer"},
								},
								"required": []string{"shapes", "distance_km", "duration_seconds"},
							},
						},
					},
					"required": []string{"shapes", "shape_encoding", "distance_km", "duration_seconds"},
				},
				"RouteMatrix": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"distances_km": map[string]any{
							"type":        "array",
							"description": "Row i, column j is the drive from point i to point j; null where no road joins them.",
							"items":       map[string]any{"type": "array", "items": map[string]any{"type": "number", "nullable": true}},
						},
						"durations_seconds": map[string]any{
							"type":  "array",
							"items": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "nullable": true}},
						},
					},
					"required": []string{"distances_km", "durations_seconds"},
				},
				"OptimizeRouteRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"job_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"origin":         map[string]any{"$ref": "#/components/schemas/RouteLocation"},
						"vehicle":        map[string]any{"$ref": "#/components/schemas/VehicleProfile"},
						"driver_shift":   map[string]any{"$ref": "#/components/schemas/DriverShift"},
						"departure_time": map[string]any{"type": "string", "format": "date-time"},
					},
					"description": "Route-planning payload built from dispatch jobs and vehicle context.",
				},
				"RouteStep": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"sequence":                  map[string]any{"type": "integer"},
						"job_id":                    map[string]any{"type": "string"},
						"stop_type":                 map[string]any{"type": "string"},
						"address":                   map[string]any{"type": "string"},
						"label":                     map[string]any{"type": "string"},
						"latitude":                  map[string]any{"type": "number"},
						"longitude":                 map[string]any{"type": "number"},
						"distance_from_previous_km": map[string]any{"type": "number"},
						"travel_seconds_from_prev":  map[string]any{"type": "integer"},
						"arrival_at":                map[string]any{"type": "string", "format": "date-time"},
						"departure_at":              map[string]any{"type": "string", "format": "date-time"},
						"eta_seconds":               map[string]any{"type": "integer"},
						"shape":                     map[string]any{"type": "string", "description": "Encoded Valhalla polyline for this leg."},
						"alternate_shapes":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Alternate encoded Valhalla polylines for this leg."},
						"maneuvers":                 map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/RouteManeuver"}},
					},
				},
				"RouteManeuver": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":                                map[string]any{"type": "integer"},
						"instruction":                         map[string]any{"type": "string"},
						"verbal_transition_alert_instruction": map[string]any{"type": "string"},
						"verbal_pre_transition_instruction":   map[string]any{"type": "string"},
						"verbal_post_transition_instruction":  map[string]any{"type": "string"},
						"street_names":                        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"time":                                map[string]any{"type": "integer"},
						"length":                              map[string]any{"type": "number"},
						"begin_shape_index":                   map[string]any{"type": "integer"},
						"end_shape_index":                     map[string]any{"type": "integer"},
						"travel_mode":                         map[string]any{"type": "string"},
						"travel_type":                         map[string]any{"type": "string"},
						"bearing_before":                      map[string]any{"type": "integer"},
						"bearing_after":                       map[string]any{"type": "integer"},
					},
				},
				"RoutePlan": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"feasible":               map[string]any{"type": "boolean"},
						"infeasibility_reasons":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"vehicle_id":             map[string]any{"type": "string"},
						"vehicle_type":           map[string]any{"type": "string"},
						"departure_time":         map[string]any{"type": "string", "format": "date-time"},
						"completion_time":        map[string]any{"type": "string", "format": "date-time"},
						"eta_seconds":            map[string]any{"type": "integer"},
						"total_distance_km":      map[string]any{"type": "number"},
						"total_duration_seconds": map[string]any{"type": "integer"},
						"ordered_steps":          map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/RouteStep"}},
						"alternate_routes":       map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/RouteAlternative"}},
					},
				},
				"RouteAlternative": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"route_index":            map[string]any{"type": "integer"},
						"completion_time":        map[string]any{"type": "string", "format": "date-time"},
						"eta_seconds":            map[string]any{"type": "integer"},
						"total_distance_km":      map[string]any{"type": "number"},
						"total_duration_seconds": map[string]any{"type": "integer"},
						"ordered_steps":          map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/RouteStep"}},
					},
				},
				"UpdateJobSchedulingRequest": map[string]any{
					"type":        "object",
					"description": "Partial update. Send at least one field. An omitted field keeps its value; time_window: null clears the window.",
					"properties": map[string]any{
						"priority":    map[string]any{"type": "string", "enum": []string{"low", "normal", "high", "urgent"}},
						"time_window": map[string]any{"allOf": []any{map[string]any{"$ref": "#/components/schemas/JobTimeWindow"}}, "nullable": true},
					},
				},
				"AssignJobRequest": map[string]any{
					"type":        "object",
					"description": "Send driver_id, vehicle_id or both. A side not sent keeps its current value. Each id sent must exist in fleet for the job's tenant. The job becomes assigned when it gets a new driver; a vehicle alone leaves its status unchanged. The driver is sent the WhatsApp instruction only when newly assigned or changed.",
					"properties": map[string]any{
						"driver_id":    map[string]any{"type": "string"},
						"driver_phone": map[string]any{"type": "string", "description": "Persisted WhatsApp phone for the assigned driver."},
						"driverPhone":  map[string]any{"type": "string", "description": "CamelCase alias for driver_phone."},
						"vehicle_id":   map[string]any{"type": "string"},
						"reason":       map[string]any{"type": "string"},
					},
					"anyOf": []any{
						map[string]any{"required": []string{"driver_id"}},
						map[string]any{"required": []string{"vehicle_id"}},
					},
				},
				"CancelJobRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"reason": map[string]any{"type": "string"},
					},
					"required": []string{"reason"},
				},
				"AcknowledgeJobRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"driver_id": map[string]any{"type": "string"},
					},
				},
				"UpdateJobStatusRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"status": map[string]any{
							"type": "string",
							"enum": []string{"created", "assigned", "en-route", "arrived", "loaded", "delivered", "cancelled"},
						},
					},
					"required": []string{"status"},
				},
				"AddPODAttachmentRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"kind":        map[string]any{"type": "string"},
						"url":         map[string]any{"type": "string"},
						"uploaded_by": map[string]any{"type": "string"},
					},
					"required": []string{"kind", "url"},
				},
				"SendJobInstructionHeaderMedia": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":     map[string]any{"type": "string", "enum": []string{"image", "video", "document"}},
						"link":     map[string]any{"type": "string"},
						"id":       map[string]any{"type": "string"},
						"filename": map[string]any{"type": "string"},
					},
				},
				"SendJobInstructionButtonParameter": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"index":   map[string]any{"type": "integer"},
						"type":    map[string]any{"type": "string", "enum": []string{"quick_reply", "url", "copy_code"}},
						"text":    map[string]any{"type": "string"},
						"payload": map[string]any{"type": "string"},
					},
					"required": []string{"index"},
				},
				"SendJobInstructionRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"driver_id":     map[string]any{"type": "string", "description": "Assigned driver id. Must match the job's assigned_driver_id."},
						"driverId":      map[string]any{"type": "string", "description": "CamelCase alias for driver_id."},
						"to":            map[string]any{"type": "string", "description": "Optional compatibility field. If provided, it must match the persisted assigned_driver_phone."},
						"recipient":     map[string]any{"type": "string", "description": "Legacy alias for to."},
						"template_name": map[string]any{"type": "string", "description": "Approved WhatsApp job_assignment template name."},
						"templateName":  map[string]any{"type": "string", "description": "CamelCase alias for template_name."},
						"language":      map[string]any{"type": "string", "description": "Optional template language override. Defaults to the template language."},
						"driver_name":   map[string]any{"type": "string", "description": "Driver display name inserted into the template variable set."},
						"driverName":    map[string]any{"type": "string", "description": "CamelCase alias for driver_name."},
						"header_media":  map[string]any{"$ref": "#/components/schemas/SendJobInstructionHeaderMedia"},
						"headerMedia":   map[string]any{"$ref": "#/components/schemas/SendJobInstructionHeaderMedia"},
						"button_parameters": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/SendJobInstructionButtonParameter"},
						},
						"buttonParameters": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/SendJobInstructionButtonParameter"},
						},
					},
					"required": []string{"driver_id", "template_name", "driver_name"},
				},
				"CreateDriverStatusRequestRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"driver_id":         map[string]any{"type": "string", "description": "Driver reporting the status. Must match the job's assigned_driver_id."},
						"driverId":          map[string]any{"type": "string", "description": "CamelCase alias for driver_id."},
						"driver_phone":      map[string]any{"type": "string", "description": "Driver WhatsApp number for compatibility checks against the stored assigned_driver_phone."},
						"driverPhone":       map[string]any{"type": "string", "description": "CamelCase alias for driver_phone."},
						"keyword":           map[string]any{"type": "string", "description": "Recognized driver keyword. Supported values: ENROUTE, ARRIVED, LOADED, DELIVERED."},
						"raw_message":       map[string]any{"type": "string"},
						"rawMessage":        map[string]any{"type": "string", "description": "CamelCase alias for raw_message."},
						"source_message_id": map[string]any{"type": "string", "description": "Inbound WhatsApp provider message id that triggered the request."},
						"sourceMessageID":   map[string]any{"type": "string", "description": "CamelCase alias for source_message_id."},
						"channel":           map[string]any{"type": "string", "description": "Origin channel. Defaults to whatsapp."},
					},
					"required": []string{"driver_id", "keyword"},
				},
				"AddJobNoteRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"text":      map[string]any{"type": "string"},
						"author_id": map[string]any{"type": "string"},
					},
					"required": []string{"text"},
				},
				"LegacyStatusRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"job_id":          map[string]any{"type": "string"},
						"previous_status": map[string]any{"type": "string"},
						"new_status":      map[string]any{"type": "string"},
						"vehicle_id":      map[string]any{"type": "string"},
						"driver_id":       map[string]any{"type": "string"},
						"reason":          map[string]any{"type": "string"},
					},
					"required": []string{"job_id", "new_status"},
				},
				"EventPublishedResponse": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"published": map[string]any{"type": "boolean"},
						"subject":   map[string]any{"type": "string"},
						"event_id":  map[string]any{"type": "string"},
					},
				},
				"JobTimelineEntry": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":          map[string]any{"type": "string"},
						"type":        map[string]any{"type": "string"},
						"summary":     map[string]any{"type": "string"},
						"occurred_at": map[string]any{"type": "string", "format": "date-time"},
						"metadata": map[string]any{
							"type":                 "object",
							"additionalProperties": map[string]any{"type": "string"},
						},
					},
				},
				"JobNote": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":         map[string]any{"type": "string"},
						"text":       map[string]any{"type": "string"},
						"author_id":  map[string]any{"type": "string"},
						"created_at": map[string]any{"type": "string", "format": "date-time"},
					},
				},
				"JobPODAttachment": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":          map[string]any{"type": "string"},
						"kind":        map[string]any{"type": "string"},
						"url":         map[string]any{"type": "string"},
						"uploaded_by": map[string]any{"type": "string"},
						"uploaded_at": map[string]any{"type": "string", "format": "date-time"},
					},
				},
				"DriverStatusRequest": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":                map[string]any{"type": "string"},
						"requested_status":  map[string]any{"type": "string", "enum": []string{"en-route", "arrived", "loaded", "delivered"}},
						"keyword":           map[string]any{"type": "string"},
						"channel":           map[string]any{"type": "string"},
						"driver_id":         map[string]any{"type": "string"},
						"driver_phone":      map[string]any{"type": "string"},
						"raw_message":       map[string]any{"type": "string"},
						"source_message_id": map[string]any{"type": "string"},
						"state":             map[string]any{"type": "string", "enum": []string{"pending", "confirmed"}},
						"requested_at":      map[string]any{"type": "string", "format": "date-time"},
						"confirmed_at":      map[string]any{"type": "string", "format": "date-time"},
						"confirmed_by":      map[string]any{"type": "string"},
					},
				},
				"Job": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":                        map[string]any{"type": "string"},
						"reference":                 map[string]any{"type": "string"},
						"pickup":                    map[string]any{"$ref": "#/components/schemas/Stop"},
						"dropoff":                   map[string]any{"$ref": "#/components/schemas/Stop"},
						"cargo_type":                map[string]any{"type": "string"},
						"cargo_description":         map[string]any{"type": "string"},
						"amount_ngn":                map[string]any{"type": "number"},
						"deadline":                  map[string]any{"type": "string", "format": "date-time"},
						"required_vehicle_type":     map[string]any{"type": "string"},
						"load_weight_kg":            map[string]any{"type": "number"},
						"load_volume_m3":            map[string]any{"type": "number"},
						"estimated_service_minutes": map[string]any{"type": "integer"},
						"priority":                  map[string]any{"type": "string", "enum": []string{"low", "normal", "high", "urgent"}},
						"time_window":               map[string]any{"$ref": "#/components/schemas/JobTimeWindow"},
						"status":                    map[string]any{"type": "string"},
						"assigned_driver_id":        map[string]any{"type": "string"},
						"assigned_driver_phone":     map[string]any{"type": "string"},
						"assigned_vehicle_id":       map[string]any{"type": "string"},
						"assigned_driver_name":      map[string]any{"type": "string", "nullable": true, "description": "From fleet. Null when no driver is assigned or fleet could not be read."},
						"assigned_vehicle_reg":      map[string]any{"type": "string", "nullable": true, "description": "From fleet. Null when no vehicle is assigned or fleet could not be read."},
						"assigned_vehicle_make":     map[string]any{"type": "string", "nullable": true},
						"assigned_vehicle_model":    map[string]any{"type": "string", "nullable": true},
						"cancellation_reason":       map[string]any{"type": "string"},
						"acknowledged_at":           map[string]any{"type": "string", "format": "date-time"},
						"delivered_at":              map[string]any{"type": "string", "format": "date-time", "description": "Set once, when the job first reaches delivered."},
						"cargo_category":            map[string]any{"type": "string"},
						"packages_count":            map[string]any{"type": "integer"},
						"cargo_unit":                map[string]any{"type": "string"},
						"cargo_value_ngn":           map[string]any{"type": "number"},
						"dimensions":                map[string]any{"type": "object", "properties": map[string]any{"length_cm": map[string]any{"type": "number"}, "width_cm": map[string]any{"type": "number"}, "height_cm": map[string]any{"type": "number"}}},
						"special_handling":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"equipment":                 map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"attachments": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/JobAttachment"},
						},
						"created_by": map[string]any{"type": "string", "nullable": true, "description": "Subject of the token that created the job. Null for jobs created before it was recorded."},
						"created_at": map[string]any{"type": "string", "format": "date-time"},
						"updated_at": map[string]any{"type": "string", "format": "date-time"},
						"timeline": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/JobTimelineEntry"},
						},
						"notes": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/JobNote"},
						},
						"pod_attachments": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/JobPODAttachment"},
						},
						"driver_status_requests": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/DriverStatusRequest"},
						},
					},
				},
				"JobResponse": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"status":  map[string]any{"type": "boolean"},
						"message": map[string]any{"type": "string"},
						"data":    map[string]any{"$ref": "#/components/schemas/Job"},
					},
				},
				"JobTimelinePayload": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"job_id": map[string]any{"type": "string"},
						"timeline": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/JobTimelineEntry"},
						},
					},
				},
				"JobTimelineResponse": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"status":  map[string]any{"type": "boolean"},
						"message": map[string]any{"type": "string"},
						"data":    map[string]any{"$ref": "#/components/schemas/JobTimelinePayload"},
					},
				},
				"JobListResponse": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"status":  map[string]any{"type": "boolean"},
						"message": map[string]any{"type": "string"},
						"data": map[string]any{
							"type":  "array",
							"items": map[string]any{"$ref": "#/components/schemas/Job"},
						},
						"meta": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"total":      map[string]any{"type": "integer"},
								"page":       map[string]any{"type": "integer"},
								"limit":      map[string]any{"type": "integer"},
								"totalPages": map[string]any{"type": "integer"},
							},
						},
					},
				},
				"DriverStatusRequestActionPayload": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"job":     map[string]any{"$ref": "#/components/schemas/Job"},
						"request": map[string]any{"$ref": "#/components/schemas/DriverStatusRequest"},
					},
				},
				"DriverStatusRequestActionResponse": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"status":  map[string]any{"type": "boolean"},
						"message": map[string]any{"type": "string"},
						"data":    map[string]any{"$ref": "#/components/schemas/DriverStatusRequestActionPayload"},
					},
				},
				"JobStatusSummary": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"total": map[string]any{"type": "integer"},
						"by_status": map[string]any{
							"type":                 "object",
							"additionalProperties": map[string]any{"type": "integer"},
							"description":          "Count per status: created, assigned, en-route, arrived, loaded, delivered, cancelled.",
						},
					},
				},
				"JobStatusSummaryResponse": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"status":  map[string]any{"type": "boolean"},
						"message": map[string]any{"type": "string"},
						"data":    map[string]any{"$ref": "#/components/schemas/JobStatusSummary"},
					},
				},
			},
		},
	})
}
