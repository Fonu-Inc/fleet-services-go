package dispatchhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/domain"
	"github.com/truckmoov/services-go/internal/dispatch/infrastructure"
	"github.com/truckmoov/services-go/pkg/activitylog"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type statusRequest struct {
	JobID          string `json:"job_id"`
	PreviousStatus string `json:"previous_status,omitempty"`
	NewStatus      string `json:"new_status"`
	VehicleID      string `json:"vehicle_id,omitempty"`
	DriverID       string `json:"driver_id,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

type stopRequest struct {
	Address      string   `json:"address"`
	ContactName  string   `json:"contact_name,omitempty"`
	ContactPhone string   `json:"contact_phone,omitempty"`
	Latitude     *float64 `json:"latitude,omitempty"`
	Longitude    *float64 `json:"longitude,omitempty"`
	Notes        string   `json:"notes,omitempty"`
	CompanyName  string   `json:"company_name,omitempty"`
	Date         string   `json:"date,omitempty"`
	TimeFrom     string   `json:"time_from,omitempty"`
	TimeTo       string   `json:"time_to,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	Group        string   `json:"group,omitempty"`
}

type timeWindowRequest struct {
	PickupStart  *string `json:"pickup_start,omitempty"`
	PickupEnd    *string `json:"pickup_end,omitempty"`
	DropoffStart *string `json:"dropoff_start,omitempty"`
	DropoffEnd   *string `json:"dropoff_end,omitempty"`
}

type createJobRequest struct {
	JobID                   string            `json:"job_id,omitempty"`
	Reference               string            `json:"reference,omitempty"`
	PickupLocation          string            `json:"pickupLocation,omitempty"`
	PickupAddress           string            `json:"pickupAddress,omitempty"`
	PickupLat               *float64          `json:"pickupLat,omitempty"`
	PickupLng               *float64          `json:"pickupLng,omitempty"`
	DeliveryLocation        string            `json:"deliveryLocation,omitempty"`
	DeliveryAddress         string            `json:"deliveryAddress,omitempty"`
	DeliveryLat             *float64          `json:"deliveryLat,omitempty"`
	DeliveryLng             *float64          `json:"deliveryLng,omitempty"`
	CargoType               string            `json:"cargoType,omitempty"`
	CargoWeight             *float64          `json:"cargoWeight,omitempty"`
	CargoDescription        string            `json:"cargoDescription,omitempty"`
	AdditionalNotes         string            `json:"additionalNotes,omitempty"`
	Notes                   string            `json:"notes,omitempty"`
	Amount                  *float64          `json:"amount,omitempty"`
	Deadline                *string           `json:"deadline,omitempty"`
	Pickup                  stopRequest       `json:"pickup"`
	Dropoff                 stopRequest       `json:"dropoff"`
	Stops                   []stopRequest     `json:"stops,omitempty"`
	RequiredVehicleType     string            `json:"required_vehicle_type,omitempty"`
	LoadWeightKg            *float64          `json:"load_weight_kg,omitempty"`
	LoadVolumeM3            float64           `json:"load_volume_m3,omitempty"`
	EstimatedServiceMinutes int               `json:"estimated_service_minutes,omitempty"`
	Priority                string            `json:"priority,omitempty"`
	TimeWindow              timeWindowRequest `json:"time_window,omitempty"`
	Cargo                   *cargoRequest     `json:"cargo,omitempty"`
}

type updateJobSchedulingRequest struct {
	Priority   *string         `json:"priority,omitempty"`
	TimeWindow json.RawMessage `json:"time_window,omitempty"`
}

func (r updateJobSchedulingRequest) timeWindow() (*domain.JobTimeWindow, error) {
	if r.TimeWindow == nil {
		return nil, nil
	}
	if bytes.Equal(bytes.TrimSpace(r.TimeWindow), []byte("null")) {
		return &domain.JobTimeWindow{}, nil
	}
	var raw timeWindowRequest
	decoder := json.NewDecoder(bytes.NewReader(r.TimeWindow))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return nil, errors.New("invalid time_window")
	}
	window, err := raw.toDomain()
	if err != nil {
		return nil, err
	}
	return &window, nil
}

type updateJobDetailsRequest struct {
	Pickup           *stopRequest   `json:"pickup,omitempty"`
	Dropoff          *stopRequest   `json:"dropoff,omitempty"`
	Stops            *[]stopRequest `json:"stops,omitempty"`
	CargoType        *string        `json:"cargo_type,omitempty"`
	CargoDescription *string        `json:"cargo_description,omitempty"`
	Amount           *float64       `json:"amount,omitempty"`
	Deadline         *string        `json:"deadline,omitempty"`
	LoadWeightKg     *float64       `json:"load_weight_kg,omitempty"`
	LoadVolumeM3     *float64       `json:"load_volume_m3,omitempty"`
	Cargo            *cargoRequest  `json:"cargo,omitempty"`
	VehicleType      *string        `json:"required_vehicle_type,omitempty"`
}

func (r updateJobDetailsRequest) patch() (domain.JobDetailsPatch, error) {
	deadline, err := parseTimeValue(r.Deadline)
	if err != nil {
		return domain.JobDetailsPatch{}, err
	}
	return domain.JobDetailsPatch{
		Pickup:           optionalStop(r.Pickup),
		Dropoff:          optionalStop(r.Dropoff),
		Stops:            r.stops(),
		CargoType:        r.CargoType,
		CargoDescription: r.CargoDescription,
		AmountNgn:        r.Amount,
		Deadline:         deadline,
		ClearDeadline:    r.Deadline != nil && deadline == nil,
		LoadWeightKg:     r.LoadWeightKg,
		LoadVolumeM3:     r.LoadVolumeM3,
		Cargo:            r.Cargo.toDomainPtr(),
		VehicleType:      r.VehicleType,
	}, nil
}

func (r updateJobDetailsRequest) stops() *[]domain.JobStop {
	if r.Stops == nil {
		return nil
	}
	stops := make([]domain.JobStop, 0, len(*r.Stops))
	for _, s := range *r.Stops {
		stops = append(stops, s.toDomain())
	}
	return &stops
}

func optionalStop(stop *stopRequest) *domain.JobStop {
	if stop == nil {
		return nil
	}
	converted := stop.toDomain()
	return &converted
}

type assignJobRequest struct {
	DriverID       string `json:"driver_id"`
	DriverPhone    string `json:"driver_phone,omitempty"`
	DriverPhoneAlt string `json:"driverPhone,omitempty"`
	VehicleID      string `json:"vehicle_id"`
	Reason         string `json:"reason,omitempty"`
}

type cancelJobRequest struct {
	Reason string `json:"reason"`
}

type acknowledgeJobRequest struct {
	DriverID string `json:"driver_id,omitempty"`
}

type updateJobStatusRequest struct {
	Status string `json:"status"`
}

type addPODAttachmentRequest struct {
	Kind       string `json:"kind"`
	URL        string `json:"url"`
	UploadedBy string `json:"uploaded_by,omitempty"`
}

type addJobNoteRequest struct {
	Text     string `json:"text"`
	AuthorID string `json:"author_id,omitempty"`
}

type sendJobInstructionHeaderMediaRequest struct {
	Type     string `json:"type,omitempty"`
	Link     string `json:"link,omitempty"`
	ID       string `json:"id,omitempty"`
	Filename string `json:"filename,omitempty"`
}

type sendJobInstructionButtonParameterRequest struct {
	Index   int    `json:"index"`
	Type    string `json:"type,omitempty"`
	Text    string `json:"text,omitempty"`
	Payload string `json:"payload,omitempty"`
}

type sendJobInstructionRequest struct {
	DriverID            string                                     `json:"driver_id,omitempty"`
	DriverIDAlt         string                                     `json:"driverId,omitempty"`
	To                  string                                     `json:"to,omitempty"`
	Recipient           string                                     `json:"recipient,omitempty"`
	TemplateName        string                                     `json:"template_name,omitempty"`
	TemplateNameAlt     string                                     `json:"templateName,omitempty"`
	Language            string                                     `json:"language,omitempty"`
	DriverName          string                                     `json:"driver_name,omitempty"`
	DriverNameAlt       string                                     `json:"driverName,omitempty"`
	HeaderMedia         *sendJobInstructionHeaderMediaRequest      `json:"header_media,omitempty"`
	HeaderMediaAlt      *sendJobInstructionHeaderMediaRequest      `json:"headerMedia,omitempty"`
	ButtonParameters    []sendJobInstructionButtonParameterRequest `json:"button_parameters,omitempty"`
	ButtonParametersAlt []sendJobInstructionButtonParameterRequest `json:"buttonParameters,omitempty"`
}

type createDriverStatusRequestRequest struct {
	DriverID           string `json:"driver_id,omitempty"`
	DriverIDAlt        string `json:"driverId,omitempty"`
	DriverPhone        string `json:"driver_phone,omitempty"`
	DriverPhoneAlt     string `json:"driverPhone,omitempty"`
	Keyword            string `json:"keyword,omitempty"`
	RawMessage         string `json:"raw_message,omitempty"`
	RawMessageAlt      string `json:"rawMessage,omitempty"`
	SourceMessageID    string `json:"source_message_id,omitempty"`
	SourceMessageIDAlt string `json:"sourceMessageID,omitempty"`
	Channel            string `json:"channel,omitempty"`
}

type routeLocationRequest struct {
	Label     string  `json:"label,omitempty"`
	Address   string  `json:"address,omitempty"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type vehicleProfileRequest struct {
	VehicleID        string  `json:"vehicle_id,omitempty"`
	VehicleType      string  `json:"vehicle_type,omitempty"`
	CapacityWeightKg float64 `json:"capacity_weight_kg,omitempty"`
	CapacityVolumeM3 float64 `json:"capacity_volume_m3,omitempty"`
	AverageSpeedKPH  float64 `json:"average_speed_kph,omitempty"`
}

type driverShiftRequest struct {
	Start *string `json:"start,omitempty"`
	End   *string `json:"end,omitempty"`
}

type optimizeRouteRequest struct {
	JobIDs        []string              `json:"job_ids"`
	Origin        routeLocationRequest  `json:"origin"`
	Vehicle       vehicleProfileRequest `json:"vehicle"`
	DriverShift   driverShiftRequest    `json:"driver_shift,omitempty"`
	DepartureTime *string               `json:"departure_time,omitempty"`
}

type Handler struct {
	publishJobStatusUseCase   *application.PublishJobStatusChangedUseCase
	jobLifecycleUseCase       *application.JobLifecycleUseCase
	routingUseCase            *application.RoutingUseCase
	sendJobInstructionUseCase *application.SendJobInstructionUseCase
	activityPublisher         *activitylog.Publisher
	fleetClient               *infrastructure.FleetClient
	ownedVehicles             ownedVehicleLister
	ownedDrivers              ownedDriverLister
	createJobOfferUseCase     *application.CreateJobOfferUseCase
	acceptJobOfferUseCase     *application.AcceptJobOfferUseCase
	declineJobOfferUseCase    *application.DeclineJobOfferUseCase
	listJobOffersUseCase      *application.ListJobOffersUseCase
	activeJobCapacityUseCase  *application.ActiveJobCapacityUseCase

	summaryFiguresUseCase         *application.SummaryFiguresUseCase
	listLinkedOperatorsUseCase    *application.ListLinkedOperatorsUseCase
	addOperatorUseCase            *application.AddOperatorUseCase
	removeOperatorUseCase         *application.RemoveOperatorUseCase
	acceptAggregatorInviteUseCase *application.AcceptAggregatorInviteUseCase
	subDispatchQueueUseCase       *application.SubDispatchQueueUseCase
	assignSubDispatchJobUseCase   *application.AssignSubDispatchJobUseCase
	operatorPerformanceUseCase    *application.OperatorPerformanceUseCase
	topPerformingOperatorsUseCase *application.TopPerformingOperatorsUseCase
	complianceSnapshotUseCase     *application.ComplianceSnapshotUseCase
	rateOperatorUseCase           *application.RateOperatorUseCase
	listSettlementsUseCase        *application.ListSettlementsUseCase
	paySettlementUseCase          *application.PaySettlementUseCase
	listAggregatorActivityUseCase *application.ListAggregatorActivityUseCase
	activeJobsMapUseCase          *application.ActiveJobsMapUseCase
	driverTripSecret              []byte
	jobAttachmentUseCase          *application.JobAttachmentUseCase
	roadRouter                    application.RoadRouter
}

// WithAggregator attaches the aggregator network overview use cases. A
// builder, matching WithJobOffers: the aggregator routes report unconfigured
// when this is never called.
func (h *Handler) WithAggregator(
	summary *application.SummaryFiguresUseCase,
	listOperators *application.ListLinkedOperatorsUseCase,
	addOperator *application.AddOperatorUseCase,
	removeOperator *application.RemoveOperatorUseCase,
	acceptInvite *application.AcceptAggregatorInviteUseCase,
	subDispatchQueue *application.SubDispatchQueueUseCase,
	assignSubDispatchJob *application.AssignSubDispatchJobUseCase,
	operatorPerformance *application.OperatorPerformanceUseCase,
	topOperators *application.TopPerformingOperatorsUseCase,
	rateOperator *application.RateOperatorUseCase,
	listSettlements *application.ListSettlementsUseCase,
	paySettlement *application.PaySettlementUseCase,
	listActivity *application.ListAggregatorActivityUseCase,
	complianceSnapshot *application.ComplianceSnapshotUseCase,
) *Handler {
	h.summaryFiguresUseCase = summary
	h.listLinkedOperatorsUseCase = listOperators
	h.addOperatorUseCase = addOperator
	h.removeOperatorUseCase = removeOperator
	h.acceptAggregatorInviteUseCase = acceptInvite
	h.subDispatchQueueUseCase = subDispatchQueue
	h.assignSubDispatchJobUseCase = assignSubDispatchJob
	h.operatorPerformanceUseCase = operatorPerformance
	h.topPerformingOperatorsUseCase = topOperators
	h.rateOperatorUseCase = rateOperator
	h.listSettlementsUseCase = listSettlements
	h.paySettlementUseCase = paySettlement
	h.listAggregatorActivityUseCase = listActivity
	h.complianceSnapshotUseCase = complianceSnapshot
	return h
}

// WithJobOffers attaches the job offer use cases.
//
// A builder rather than more constructor arguments, matching the notification
// service's WithCampaigns: the offer routes report unconfigured when this is
// never called, so a deployment can start without it.
func (h *Handler) WithActiveJobsMap(useCase *application.ActiveJobsMapUseCase) *Handler {
	h.activeJobsMapUseCase = useCase
	return h
}

func (h *Handler) WithJobOffers(
	create *application.CreateJobOfferUseCase,
	accept *application.AcceptJobOfferUseCase,
	decline *application.DeclineJobOfferUseCase,
	list *application.ListJobOffersUseCase,
	capacity *application.ActiveJobCapacityUseCase,
) *Handler {
	h.createJobOfferUseCase = create
	h.acceptJobOfferUseCase = accept
	h.declineJobOfferUseCase = decline
	h.listJobOffersUseCase = list
	h.activeJobCapacityUseCase = capacity
	return h
}

func NewHandler(
	publishJobStatusUseCase *application.PublishJobStatusChangedUseCase,
	jobLifecycleUseCase *application.JobLifecycleUseCase,
	routingUseCase *application.RoutingUseCase,
	sendJobInstructionUseCase *application.SendJobInstructionUseCase,
	activityPublisher *activitylog.Publisher,
	fleetClient *infrastructure.FleetClient,
) *Handler {
	handler := &Handler{
		publishJobStatusUseCase:   publishJobStatusUseCase,
		jobLifecycleUseCase:       jobLifecycleUseCase,
		routingUseCase:            routingUseCase,
		sendJobInstructionUseCase: sendJobInstructionUseCase,
		activityPublisher:         activityPublisher,
		fleetClient:               fleetClient,
	}
	if fleetClient != nil {
		handler.ownedVehicles = fleetClient
		handler.ownedDrivers = fleetClient
	}
	return handler
}

// jobWithAssignments flattens domain.Job and adds driver/vehicle display details
// fetched from the fleet service, so API consumers don't need a second round-trip.
// Always present, null when nothing is assigned or fleet could not be read,
// so a client never has to tell a missing field from an empty one.
type jobWithAssignments struct {
	domain.Job
	AssignedDriverName   *string `json:"assigned_driver_name"`
	AssignedVehicleReg   *string `json:"assigned_vehicle_reg"`
	AssignedVehicleMake  *string `json:"assigned_vehicle_make"`
	AssignedVehicleModel *string `json:"assigned_vehicle_model"`
}

func (h *Handler) respondJob(w http.ResponseWriter, r *http.Request, status int, job domain.Job) {
	httpx.WriteOK(w, status, h.enrichJob(r.Context(), job.TenantID, job))
}

func nonEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (h *Handler) enrichJob(ctx context.Context, tenantID string, job domain.Job) jobWithAssignments {
	return h.enrichJobs(ctx, tenantID, []domain.Job{job})[0]
}

const fleetLookupConcurrency = 8

// enrichJobs looks each driver and vehicle up once and in parallel, so a page
// costs one round of fleet calls instead of two sequential calls per job.
func (h *Handler) enrichJobs(ctx context.Context, tenantID string, jobs []domain.Job) []jobWithAssignments {
	enriched := make([]jobWithAssignments, len(jobs))
	for i, job := range jobs {
		enriched[i] = jobWithAssignments{Job: job}
	}
	if h.fleetClient == nil {
		return enriched
	}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		drivers  = map[string]infrastructure.FleetDriver{}
		vehicles = map[string]infrastructure.FleetVehicle{}
		started  = map[string]bool{}
		slots    = make(chan struct{}, fleetLookupConcurrency)
	)
	lookup := func(key string, fetch func()) {
		if started[key] {
			return
		}
		started[key] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			fetch()
		}()
	}
	for _, job := range jobs {
		if id := job.AssignedDriverID; id != "" {
			lookup("driver:"+id, func() {
				driver, err := h.fleetClient.GetDriver(ctx, tenantID, id)
				if err != nil {
					log.Printf("dispatch: enrichJobs: fleet GetDriver failed for driver_id=%s tenant_id=%s: %v", id, tenantID, err)
					return
				}
				mu.Lock()
				drivers[id] = driver
				mu.Unlock()
			})
		}
		if id := job.AssignedVehicleID; id != "" {
			lookup("vehicle:"+id, func() {
				vehicle, err := h.fleetClient.GetVehicle(ctx, tenantID, id)
				if err != nil {
					log.Printf("dispatch: enrichJobs: fleet GetVehicle failed for vehicle_id=%s tenant_id=%s: %v", id, tenantID, err)
					return
				}
				mu.Lock()
				vehicles[id] = vehicle
				mu.Unlock()
			})
		}
	}
	wg.Wait()

	for i, job := range jobs {
		if driver, ok := drivers[job.AssignedDriverID]; ok {
			enriched[i].AssignedDriverName = nonEmpty(driver.Name)
		}
		if vehicle, ok := vehicles[job.AssignedVehicleID]; ok {
			enriched[i].AssignedVehicleReg = nonEmpty(vehicle.PlateNumber)
			enriched[i].AssignedVehicleMake = nonEmpty(vehicle.Make)
			enriched[i].AssignedVehicleModel = nonEmpty(vehicle.Model)
		}
	}
	return enriched
}

func (h *Handler) RegisterRoutes(routes *httpx.Routes) {
	routes.HandleFunc("/dispatch/health", []httpx.Audience{httpx.Public}, httpx.None(), h.health)
	routes.HandleFunc("/health", []httpx.Audience{httpx.Public}, httpx.None(), h.health)
	routes.HandleFunc("/dispatch/docs", []httpx.Audience{httpx.Public}, httpx.None(), h.docsUI)
	routes.HandleFunc("/dispatch/docs/openapi.json", []httpx.Audience{httpx.Public}, httpx.None(), h.docsOpenAPI)
	routes.HandleFunc("/docs/dispatch", []httpx.Audience{httpx.Public}, httpx.None(), h.docsUI)
	routes.HandleFunc("/docs/dispatch/openapi.json", []httpx.Audience{httpx.Public}, httpx.None(), h.docsOpenAPI)
	routes.HandleFunc("/dispatch/jobs", []httpx.Audience{httpx.Tenant, httpx.Service}, httpx.On("tenant.dispatch"), h.jobsCollection)
	routes.HandleFunc("/dispatch/jobs/summary", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.dispatch"), h.jobsSummary)
	routes.HandleFunc("/dispatch/jobs/map", []httpx.Audience{httpx.Tenant, httpx.Service}, httpx.On("tenant.dispatch"), h.activeJobsMap)
	routes.HandleFunc("/dispatch/jobs/", []httpx.Audience{httpx.Tenant, httpx.Service}, httpx.On("tenant.dispatch"), h.jobResource)
	routes.HandleFunc("/dispatch/driver-trips/", []httpx.Audience{httpx.Public}, httpx.None(), h.driverTrip)
	routes.HandleFunc("/dispatch/routes/optimize", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.dispatch"), h.optimizeRoute)
	routes.HandleFunc("/dispatch/routes/preview", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.dispatch"), h.routePreview)
	routes.HandleFunc("/dispatch/routes/matrix", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.dispatch"), h.routeMatrix)
	// Legacy contract kept for existing integrations that publish status events directly.
	routes.HandleFunc("/dispatch/jobs/status", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.dispatch"), h.updateStatus)
	routes.HandleFunc("/dispatch/job-offers", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.dispatch"), hiddenFromOwnerOperators(h.jobOffers))
	routes.HandleFunc("/dispatch/job-offers/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.dispatch"), hiddenFromOwnerOperators(h.jobOfferByPath))
	routes.HandleFunc("/dispatch/job-offers/capacity", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.dispatch"), hiddenFromOwnerOperators(h.jobOfferCapacity))
	routes.HandleFunc("/dispatch/aggregator/summary", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorSummary))
	routes.HandleFunc("/dispatch/aggregator/operators", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorOperators))
	routes.HandleFunc("/dispatch/aggregator/operators/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorOperatorByPath))
	routes.HandleFunc("/dispatch/aggregator/invites/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorInviteByPath))
	routes.HandleFunc("/dispatch/aggregator/sub-dispatch", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorSubDispatchQueue))
	routes.HandleFunc("/dispatch/aggregator/sub-dispatch/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorSubDispatchByPath))
	routes.HandleFunc("/dispatch/aggregator/performance", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorPerformance))
	routes.HandleFunc("/dispatch/aggregator/top-operators", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorTopOperators))
	routes.HandleFunc("/dispatch/aggregator/ratings", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorRatings))
	routes.HandleFunc("/dispatch/aggregator/settlements", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorSettlements))
	routes.HandleFunc("/dispatch/aggregator/settlements/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorSettlementByPath))
	routes.HandleFunc("/dispatch/aggregator/activity", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorActivity))
	routes.HandleFunc("/dispatch/aggregator/compliance-snapshot", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.aggregator"), hiddenFromOwnerOperators(h.aggregatorComplianceSnapshot))
}

func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteSuccess(w, http.StatusOK, "ok", map[string]any{"service": "dispatch"})
}

func (h *Handler) jobsCollection(w http.ResponseWriter, r *http.Request) {
	if h.jobLifecycleUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "job lifecycle is not configured")
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.listJobs(w, r)
		return
	case http.MethodPost:
		h.createJob(w, r)
		return
	default:
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
}

func (h *Handler) createJob(w http.ResponseWriter, r *http.Request) {
	var req createJobRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	timeWindow, err := req.TimeWindow.toDomain()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	deadline, err := parseTimeValue(req.Deadline)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.CreateJob(r.Context(), application.CreateJobCommand{
		TenantID:                tenantID,
		JobID:                   req.JobID,
		Reference:               req.Reference,
		Pickup:                  req.pickupStop().toDomain(),
		Dropoff:                 req.dropoffStop().toDomain(),
		Stops:                   req.stops(),
		CargoType:               req.CargoType,
		CargoDescription:        req.CargoDescription,
		Cargo:                   req.Cargo.toDomain(),
		InitialNote:             req.initialNote(),
		AmountNgn:               req.amountNgn(),
		Deadline:                deadline,
		RequiredVehicleType:     req.RequiredVehicleType,
		LoadWeightKg:            req.loadWeightKg(),
		LoadVolumeM3:            req.LoadVolumeM3,
		EstimatedServiceMinutes: req.EstimatedServiceMinutes,
		Priority:                req.Priority,
		TimeWindow:              timeWindow,
		CreatedBy:               requestSubject(r),
	})
	if err != nil {
		respondCreateJobError(w, err)
		return
	}

	h.respondJob(w, r, http.StatusCreated, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.created",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Dispatch job created",
		Metadata: map[string]any{
			"reference":           job.Reference,
			"assigned_driver_id":  job.AssignedDriverID,
			"assigned_vehicle_id": job.AssignedVehicleID,
			"status":              job.Status,
		},
	})
}

func requestSubject(r *http.Request) string {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok {
		return ""
	}
	return strings.TrimSpace(claims.Subject)
}

func respondCreateJobError(w http.ResponseWriter, err error) {
	if errors.Is(err, application.ErrJobAlreadyExists) {
		httpx.WriteError(w, http.StatusConflict, err.Error())
		return
	}
	httpx.WriteError(w, http.StatusBadRequest, err.Error())
}

func (h *Handler) resolveTenantID(r *http.Request) (string, error) {
	tenantID := strings.TrimSpace(httpx.TenantIDFromRequest(r))
	if tenantID == "" {
		return "", errors.New("authenticated tenant context is required")
	}
	return tenantID, nil
}

func (h *Handler) requireTenantID(w http.ResponseWriter, r *http.Request) (string, bool) {
	tenantID, err := h.resolveTenantID(r)
	if err != nil {
		httpx.WriteError(w, http.StatusUnauthorized, err.Error())
		return "", false
	}
	return tenantID, true
}

func decodeJSONBody(r *http.Request, dest any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(dest)
}

func rejectClientTenantQuery(w http.ResponseWriter, r *http.Request) bool {
	query := r.URL.Query()
	if _, ok := query["tenant_id"]; ok {
		httpx.WriteError(w, http.StatusBadRequest, "tenant_id must not be supplied; tenant context is derived from the access token")
		return true
	}
	if _, ok := query["tenantId"]; ok {
		httpx.WriteError(w, http.StatusBadRequest, "tenantId must not be supplied; tenant context is derived from the access token")
		return true
	}
	return false
}

func authenticatedDispatcherTenantID(r *http.Request) (string, int, bool) {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil {
		return "", http.StatusUnauthorized, false
	}
	if strings.TrimSpace(claims.TenantID) == "" {
		return "", http.StatusUnauthorized, false
	}
	if !isDispatcherCapableRole(claims.Role) {
		return "", http.StatusForbidden, false
	}
	return strings.TrimSpace(claims.TenantID), http.StatusOK, true
}

// jobActorTenantID admits dispatchers and owner operators, who run their own
// trips; an owner operator only reaches jobs in their scope, others read as missing.
func (h *Handler) jobActorTenantID(w http.ResponseWriter, r *http.Request, jobID string) (string, bool) {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil || strings.TrimSpace(claims.TenantID) == "" {
		httpx.WriteError(w, http.StatusUnauthorized, http.StatusText(http.StatusUnauthorized))
		return "", false
	}
	if !isDispatcherCapableRole(claims.Role) && !strings.EqualFold(strings.TrimSpace(claims.Role), ownerOperatorRole) {
		httpx.WriteError(w, http.StatusForbidden, http.StatusText(http.StatusForbidden))
		return "", false
	}
	if !h.jobsVisible(r, h.jobScopeFor(r), jobID) {
		httpx.NotFound(w, r)
		return "", false
	}
	return strings.TrimSpace(claims.TenantID), true
}

func isDispatcherCapableRole(role string) bool {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "DISPATCHER", "OPERATIONS_MANAGER", "FLEET_ADMIN", "PLATFORM_ADMIN", "ENTERPRISE_ADMIN":
		return true
	default:
		return false
	}
}

func (h *Handler) jobsSummary(w http.ResponseWriter, r *http.Request) {
	if h.jobLifecycleUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "job lifecycle is not configured")
		return
	}
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}
	if rejectClientTenantQuery(w, r) {
		return
	}

	summary, err := h.jobLifecycleUseCase.SummarizeJobs(r.Context(), tenantID, h.jobScopeFor(r))
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, summary)
}

func (h *Handler) listJobs(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}
	if rejectClientTenantQuery(w, r) {
		return
	}

	q := r.URL.Query()
	pageRequest, err := httpx.ParsePageRequest(q)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	createdFrom, err := parseOptionalTime(q.Get("created_from"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "created_from must be an RFC 3339 time")
		return
	}
	createdTo, err := parseOptionalTime(q.Get("created_to"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "created_to must be an RFC 3339 time")
		return
	}
	filter := application.ListJobsFilter{
		Status:       q.Get("status"),
		Query:        q.Get("query"),
		DriverID:     q.Get("driver_id"),
		VehicleID:    q.Get("vehicle_id"),
		AmountFrom:   parseOptionalFloat(q.Get("amount_from")),
		AmountTo:     parseOptionalFloat(q.Get("amount_to")),
		Deadline:     parseOptionalDate(q.Get("deadline")),
		CreatedFrom:  createdFrom,
		CreatedTo:    createdTo,
		DeadlineFrom: parseOptionalInstant(q.Get("deadline_from")),
		DeadlineTo:   parseOptionalInstant(q.Get("deadline_to")),
		WeightFromKg: parseOptionalFloat(q.Get("weight_from")),
		WeightToKg:   parseOptionalFloat(q.Get("weight_to")),
		Scope:        h.jobScopeFor(r),
	}

	jobs, err := h.jobLifecycleUseCase.ListJobs(r.Context(), tenantID, filter)
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	page, meta := httpx.Paginate(jobs, pageRequest)
	// Service readers that only need ids and statuses skip the fleet name lookups.
	if q.Get("enrich") == "false" {
		httpx.WritePage(w, http.StatusOK, page, meta)
		return
	}
	httpx.WritePage(w, http.StatusOK, h.enrichJobs(r.Context(), tenantID, page), meta)
}

// activeJobsMap serves the live delivery map: active jobs, their stops in
// order, and the route geometry between them.
func (h *Handler) activeJobsMap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.activeJobsMapUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "active jobs map is not configured")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}
	if rejectClientTenantQuery(w, r) {
		return
	}

	result, err := h.activeJobsMapUseCase.Execute(r.Context(), tenantID, h.jobScopeFor(r))
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}

	httpx.WriteOK(w, http.StatusOK, result)
}

// parseOptionalFloat returns a pointer to the parsed value, or nil when the
// query param is absent or unparseable (treated as "no filter").
func parseOptionalFloat(raw string) *float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil
	}
	return &v
}

// parseOptionalInstant parses an RFC3339 timestamp, or nil when absent/unparseable.
func parseOptionalInstant(raw string) *time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	return &t
}

// parseOptionalDate parses a calendar date (YYYY-MM-DD, or a full RFC3339
// timestamp) into midnight UTC of that day, or nil when absent/unparseable.
func parseOptionalTime(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func parseOptionalDate(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return &t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		return &day
	}
	return nil
}

func (h *Handler) jobResource(w http.ResponseWriter, r *http.Request) {
	if h.jobLifecycleUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "job lifecycle is not configured")
		return
	}

	jobID, action, ok := parseJobResourcePath(r.URL.Path)
	if !ok {
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	scope := h.jobScopeFor(r)
	if !h.jobsVisible(r, scope, jobID) {
		writeJobNotFound(w)
		return
	}

	switch action {
	case "":
		switch r.Method {
		case http.MethodGet:
			h.getJob(w, r, jobID)
		case http.MethodPatch, http.MethodPut:
			h.updateJobDetails(w, r, jobID)
		case http.MethodDelete:
			h.deleteJob(w, r, jobID)
		default:
			httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	case "scheduling":
		h.updateJobScheduling(w, r, jobID)
	case "assign":
		h.assignJob(w, r, jobID, scope)
	case "cancel":
		h.cancelJob(w, r, jobID)
	case "acknowledge":
		h.acknowledgeJob(w, r, jobID)
	case "status":
		h.updateJobLifecycleStatus(w, r, jobID)
	case "timeline":
		h.getJobTimeline(w, r, jobID)
	case "send-whatsapp-instruction":
		h.sendWhatsAppInstruction(w, r, jobID)
	case "driver-status-requests":
		h.createDriverStatusRequest(w, r, jobID)
	case "pod-attachments":
		h.addPODAttachment(w, r, jobID)
	case "notes":
		h.addJobNote(w, r, jobID)
	case "driver-instruction-outcome":
		h.recordDriverInstructionOutcome(w, r, jobID)
	case "resend-instruction":
		h.resendDriverInstruction(w, r, jobID)
	case "driver-link":
		h.driverTripLink(w, r, jobID)
	case "attachments":
		h.addJobAttachment(w, r, jobID)
	default:
		if attachmentID, isAttachment := strings.CutPrefix(action, "attachments/"); isAttachment {
			h.openJobAttachment(w, r, jobID, strings.Trim(attachmentID, "/"))
			return
		}
		if strings.HasPrefix(action, "driver-status-requests/") && strings.HasSuffix(action, "/confirm") {
			requestID := strings.TrimSuffix(strings.TrimPrefix(action, "driver-status-requests/"), "/confirm")
			requestID = strings.Trim(requestID, "/")
			if requestID == "" {
				httpx.WriteError(w, http.StatusNotFound, "not found")
				return
			}
			h.confirmDriverStatusRequest(w, r, jobID, requestID)
			return
		}
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
}

func (h *Handler) getJob(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.GetJob(r.Context(), tenantID, jobID)
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
}

func (h *Handler) updateJobDetails(w http.ResponseWriter, r *http.Request, jobID string) {
	var req updateJobDetailsRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	patch, err := req.patch()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.UpdateDetails(r.Context(), application.UpdateJobDetailsCommand{
		TenantID: tenantID,
		JobID:    jobID,
		Patch:    patch,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.details.updated",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Dispatch job details updated",
		Metadata: map[string]any{
			"amount_ngn": job.AmountNgn,
			"deadline":   job.Deadline,
		},
	})
}

func (h *Handler) deleteJob(w http.ResponseWriter, r *http.Request, jobID string) {
	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	if err := h.jobLifecycleUseCase.DeleteJob(r.Context(), application.DeleteJobCommand{
		TenantID: tenantID,
		JobID:    jobID,
	}); err != nil {
		respondLifecycleError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, nil)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.deleted",
		EntityType: "job",
		EntityID:   jobID,
		Summary:    "Dispatch job deleted",
	})
}

func (h *Handler) updateJobScheduling(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodPatch && r.Method != http.MethodPut {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req updateJobSchedulingRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	timeWindow, err := req.timeWindow()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.UpdateScheduling(r.Context(), application.UpdateJobSchedulingCommand{
		TenantID:   tenantID,
		JobID:      jobID,
		Priority:   req.Priority,
		TimeWindow: timeWindow,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.scheduling.updated",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Dispatch job scheduling updated",
		Metadata: map[string]any{
			"priority":    job.Priority,
			"time_window": job.TimeWindow,
		},
	})
}

func (h *Handler) assignJob(w http.ResponseWriter, r *http.Request, jobID string, scope *application.JobScope) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req assignJobRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !allowsNamedVehicle(scope, req.VehicleID) {
		httpx.WriteError(w, http.StatusNotFound, "vehicle not found")
		return
	}
	if !h.allowsNamedDriver(r, req.DriverID) {
		httpx.WriteError(w, http.StatusNotFound, "driver not found")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.AssignJob(r.Context(), application.AssignJobCommand{
		TenantID:    tenantID,
		JobID:       jobID,
		DriverID:    req.DriverID,
		DriverPhone: firstNonEmptyDispatchValue(req.DriverPhone, req.DriverPhoneAlt),
		VehicleID:   req.VehicleID,
		Reason:      req.Reason,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.assigned",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Dispatch job assigned",
		Metadata: map[string]any{
			"driver_id":  req.DriverID,
			"vehicle_id": req.VehicleID,
			"reason":     req.Reason,
			"status":     job.Status,
		},
	})
}

func (h *Handler) cancelJob(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req cancelJobRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.CancelJob(r.Context(), application.CancelJobCommand{
		TenantID: tenantID,
		JobID:    jobID,
		Reason:   req.Reason,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.cancelled",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Dispatch job cancelled",
		Metadata: map[string]any{
			"reason": req.Reason,
			"status": job.Status,
		},
	})
}

func (h *Handler) acknowledgeJob(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req acknowledgeJobRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.AcknowledgeJob(r.Context(), application.AcknowledgeJobCommand{
		TenantID: tenantID,
		JobID:    jobID,
		DriverID: req.DriverID,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.acknowledged",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Dispatch job acknowledged",
		Metadata: map[string]any{
			"driver_id": req.DriverID,
			"status":    job.Status,
		},
	})
}

func (h *Handler) updateJobLifecycleStatus(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, ok := h.jobActorTenantID(w, r, jobID)
	if !ok {
		return
	}

	var req updateJobStatusRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	job, err := h.jobLifecycleUseCase.UpdateJobStatus(r.Context(), application.UpdateJobStatusCommand{
		TenantID: tenantID,
		JobID:    jobID,
		Status:   req.Status,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
}

func (h *Handler) createDriverStatusRequest(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, authStatus, ok := authenticatedDispatcherTenantID(r)
	if !ok {
		httpx.WriteError(w, authStatus, http.StatusText(authStatus))
		return
	}

	var req createDriverStatusRequestRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	job, request, err := h.jobLifecycleUseCase.CreateDriverStatusRequest(r.Context(), application.CreateDriverStatusRequestCommand{
		TenantID:        tenantID,
		JobID:           jobID,
		DriverID:        firstNonEmptyDispatchValue(req.DriverID, req.DriverIDAlt),
		DriverPhone:     firstNonEmptyDispatchValue(req.DriverPhone, req.DriverPhoneAlt),
		Keyword:         strings.TrimSpace(req.Keyword),
		RawMessage:      firstNonEmptyDispatchValue(req.RawMessage, req.RawMessageAlt),
		SourceMessageID: firstNonEmptyDispatchValue(req.SourceMessageID, req.SourceMessageIDAlt),
		Channel:         firstNonEmptyDispatchValue(req.Channel, "whatsapp"),
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}

	httpx.WriteOK(w, http.StatusCreated, map[string]any{"job": job, "request": request})
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.driver_status_request.created",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Driver status update request captured",
		Metadata: map[string]any{
			"request_id":    request.ID,
			"requested_for": request.RequestedStatus,
			"driver_id":     request.DriverID,
			"driver_phone":  request.DriverPhone,
			"channel":       request.Channel,
		},
	})
}

func (h *Handler) confirmDriverStatusRequest(w http.ResponseWriter, r *http.Request, jobID, requestID string) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, ok := h.jobActorTenantID(w, r, jobID)
	if !ok {
		return
	}
	claims, _ := httpx.ClaimsFromRequest(r)
	confirmedBy := firstNonEmptyDispatchValue(claims.Subject, claims.Email)

	job, request, err := h.jobLifecycleUseCase.ConfirmDriverStatusRequest(r.Context(), application.ConfirmDriverStatusRequestCommand{
		TenantID:    tenantID,
		JobID:       jobID,
		RequestID:   requestID,
		ConfirmedBy: confirmedBy,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}

	httpx.WriteOK(w, http.StatusOK, map[string]any{"job": job, "request": request})
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.driver_status_request.confirmed",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Driver status update request confirmed",
		Metadata: map[string]any{
			"request_id":    request.ID,
			"confirmed_by":  confirmedBy,
			"requested_for": request.RequestedStatus,
			"status":        job.Status,
		},
	})
}

func (h *Handler) getJobTimeline(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	timeline, err := h.jobLifecycleUseCase.GetTimeline(r.Context(), tenantID, jobID)
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"job_id": jobID, "timeline": timeline})
}

func (h *Handler) sendWhatsAppInstruction(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.sendJobInstructionUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "job instruction sending is not configured")
		return
	}

	var req sendJobInstructionRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	// Dispatch owns the job payload and now persists the assigned driver's WhatsApp number on the job.
	// The optional request recipient is only accepted as a compatibility check and must match the stored value.
	job, err := h.sendJobInstructionUseCase.Execute(r.Context(), application.SendJobInstructionCommand{
		TenantID:         tenantID,
		JobID:            jobID,
		DriverID:         firstNonEmptyDispatchValue(req.DriverID, req.DriverIDAlt),
		Recipient:        firstNonEmptyDispatchValue(req.To, req.Recipient),
		TemplateName:     firstNonEmptyDispatchValue(req.TemplateName, req.TemplateNameAlt),
		Language:         strings.TrimSpace(req.Language),
		DriverName:       firstNonEmptyDispatchValue(req.DriverName, req.DriverNameAlt),
		HeaderMedia:      normalizeDispatchHeaderMedia(firstNonNilDispatchHeaderMedia(req.HeaderMedia, req.HeaderMediaAlt)),
		ButtonParameters: normalizeDispatchButtonParameters(req.ButtonParameters, req.ButtonParametersAlt),
	})
	if err != nil {
		switch {
		case errors.Is(err, application.ErrJobNotFound):
			httpx.WriteError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, application.ErrJobInstructionJobIDRequired),
			errors.Is(err, application.ErrJobInstructionDriverIDRequired),
			errors.Is(err, application.ErrJobInstructionTemplateNameRequired),
			errors.Is(err, application.ErrJobInstructionDriverNameRequired),
			errors.Is(err, application.ErrJobInstructionCargoRequired):
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, application.ErrJobInstructionJobNotAssigned),
			errors.Is(err, application.ErrJobInstructionAssignedPhoneRequired),
			errors.Is(err, application.ErrJobInstructionDriverMismatch),
			errors.Is(err, application.ErrJobInstructionRecipientMismatch),
			errors.Is(err, application.ErrJobInstructionStatusNotSendable),
			errors.Is(err, application.ErrJobChanged):
			httpx.WriteError(w, http.StatusConflict, err.Error())
		default:
			httpx.WriteError(w, http.StatusBadGateway, err.Error())
		}
		return
	}

	h.respondJob(w, r, http.StatusOK, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.whatsapp_instruction.sent",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "WhatsApp job instruction sent",
		Metadata: map[string]any{
			"driver_id":     firstNonEmptyDispatchValue(req.DriverID, req.DriverIDAlt),
			"template_name": firstNonEmptyDispatchValue(req.TemplateName, req.TemplateNameAlt),
			"status":        job.Status,
		},
	})
}

func (h *Handler) addPODAttachment(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req addPODAttachmentRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.AddPODAttachment(r.Context(), application.AddJobPODAttachmentCommand{
		TenantID:   tenantID,
		JobID:      jobID,
		Kind:       req.Kind,
		URL:        req.URL,
		UploadedBy: req.UploadedBy,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.pod_attachment.added",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Job POD attachment added",
		Metadata: map[string]any{
			"kind":        req.Kind,
			"url":         req.URL,
			"uploaded_by": req.UploadedBy,
		},
	})
}

func (h *Handler) addJobNote(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req addJobNoteRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.AddNote(r.Context(), application.AddJobNoteCommand{
		TenantID: tenantID,
		JobID:    jobID,
		Text:     req.Text,
		AuthorID: req.AuthorID,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     "job.note.added",
		EntityType: "job",
		EntityID:   job.ID,
		Summary:    "Dispatch job note added",
		Metadata: map[string]any{
			"author_id": req.AuthorID,
		},
	})
}

func (h *Handler) updateStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req statusRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if scope := h.jobScopeFor(r); !h.jobsVisible(r, scope, req.JobID) || !allowsNamedVehicle(scope, req.VehicleID) || !h.allowsNamedDriver(r, req.DriverID) {
		writeJobNotFound(w)
		return
	}

	tenantID, ok := h.requireTenantID(w, r)
	if !ok {
		return
	}

	result, err := h.publishJobStatusUseCase.Execute(r.Context(), application.PublishJobStatusChangedCommand{
		TenantID:          tenantID,
		JobID:             req.JobID,
		PreviousStatus:    req.PreviousStatus,
		NewStatus:         req.NewStatus,
		AssignedDriverID:  req.DriverID,
		AssignedVehicleID: req.VehicleID,
		Reason:            req.Reason,
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	httpx.WriteOK(w, http.StatusAccepted, result)
}

func (h *Handler) optimizeRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req optimizeRouteRequest
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if h.routingUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "routing is not configured")
		return
	}
	if !h.jobsVisible(r, h.jobScopeFor(r), req.JobIDs...) {
		writeJobNotFound(w)
		return
	}

	tenantID, _ := h.resolveTenantID(r)
	departureTime, err := parseTimeValue(req.DepartureTime)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	driverShift, err := req.DriverShift.toDomain()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	plan, err := h.routingUseCase.OptimizeRoute(r.Context(), application.OptimizeRouteCommand{
		TenantID:      tenantID,
		JobIDs:        req.JobIDs,
		Origin:        req.Origin.toDomain(),
		Vehicle:       req.Vehicle.toDomain(),
		DriverShift:   driverShift,
		DepartureTime: departureTime,
	})
	if err != nil {
		respondLifecycleError(w, err)
		return
	}

	httpx.WriteOK(w, http.StatusOK, plan)
}

func (h *Handler) publishActivity(r *http.Request, command activitylog.PublishCommand) {
	if h.activityPublisher == nil {
		return
	}

	if claims, ok := httpx.ClaimsFromRequest(r); ok && claims != nil {
		if command.ActorID == "" {
			command.ActorID = firstNonEmptyDispatchValue(strings.TrimSpace(claims.Subject), strings.TrimSpace(claims.Email))
		}
		if command.ActorRole == "" {
			command.ActorRole = strings.TrimSpace(claims.Role)
		}
	}

	if command.OccurredAt.IsZero() {
		command.OccurredAt = time.Now().UTC()
	}

	if err := h.activityPublisher.Publish(r.Context(), command); err != nil {
		// Activity logging is best-effort and should not fail the primary request path.
	}
}

func parseJobResourcePath(path string) (jobID, action string, ok bool) {
	trimmed := strings.TrimPrefix(path, "/dispatch/jobs/")
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return "", "", false
	}

	parts := strings.Split(trimmed, "/")
	if len(parts) == 1 {
		return parts[0], "", true
	}
	return parts[0], strings.Join(parts[1:], "/"), true
}

func respondLifecycleError(w http.ResponseWriter, err error) {
	if respondFleetLookupError(w, err) {
		return
	}
	if err == application.ErrJobNotFound {
		httpx.WriteError(w, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, application.ErrJobChanged) {
		httpx.WriteError(w, http.StatusConflict, err.Error())
		return
	}
	if err == application.ErrDriverStatusRequestNotFound {
		httpx.WriteError(w, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, application.ErrJobInstructionStatusNotSendable) {
		httpx.WriteError(w, http.StatusConflict, err.Error())
		return
	}
	if errors.Is(err, application.ErrJobInstructionDriverMismatch) {
		httpx.WriteError(w, http.StatusConflict, err.Error())
		return
	}
	if strings.Contains(strings.ToLower(err.Error()), "already has a pending driver status request") ||
		strings.Contains(strings.ToLower(err.Error()), "must be the next workflow status") ||
		strings.Contains(strings.ToLower(err.Error()), "belongs to a different driver") ||
		strings.Contains(strings.ToLower(err.Error()), "phone number does not match") ||
		strings.Contains(strings.ToLower(err.Error()), "cannot report driver status") ||
		strings.Contains(strings.ToLower(err.Error()), "cannot confirm driver status request") {
		httpx.WriteError(w, http.StatusConflict, err.Error())
		return
	}
	httpx.WriteError(w, http.StatusBadRequest, err.Error())
}

// respondFleetLookupError reports a driver or vehicle fleet refused, or fleet
// being unreachable, without leaking the underlying fleet error.
func respondFleetLookupError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, application.ErrDriverNotFound):
		httpx.WriteError(w, http.StatusNotFound, application.ErrDriverNotFound.Error())
	case errors.Is(err, application.ErrVehicleNotFound):
		httpx.WriteError(w, http.StatusNotFound, application.ErrVehicleNotFound.Error())
	case errors.Is(err, application.ErrVehicleMaintenanceBlocked):
		httpx.WriteError(w, http.StatusConflict, err.Error())
	case errors.Is(err, application.ErrFleetUnavailable):
		log.Printf("dispatch: fleet lookup failed: %v", err)
		httpx.WriteError(w, http.StatusServiceUnavailable, application.ErrFleetUnavailable.Error())
	default:
		return false
	}
	return true
}

func (s stopRequest) toDomain() domain.JobStop {
	return domain.JobStop{
		Address:      s.Address,
		ContactName:  s.ContactName,
		ContactPhone: s.ContactPhone,
		Latitude:     s.Latitude,
		Longitude:    s.Longitude,
		Notes:        s.Notes,
		CompanyName:  s.CompanyName,
		Date:         s.Date,
		TimeFrom:     s.TimeFrom,
		TimeTo:       s.TimeTo,
		Kind:         s.Kind,
		Group:        s.Group,
	}
}

func (r createJobRequest) pickupStop() stopRequest {
	if strings.TrimSpace(r.Pickup.Address) != "" || r.Pickup.Latitude != nil || r.Pickup.Longitude != nil {
		return r.Pickup
	}

	address := strings.TrimSpace(r.PickupLocation)
	if address == "" {
		address = r.PickupAddress
	}
	return stopRequest{
		Address:   address,
		Latitude:  r.PickupLat,
		Longitude: r.PickupLng,
	}
}

func (r createJobRequest) dropoffStop() stopRequest {
	if strings.TrimSpace(r.Dropoff.Address) != "" || r.Dropoff.Latitude != nil || r.Dropoff.Longitude != nil {
		return r.Dropoff
	}

	address := strings.TrimSpace(r.DeliveryLocation)
	if address == "" {
		address = r.DeliveryAddress
	}
	return stopRequest{
		Address:   address,
		Latitude:  r.DeliveryLat,
		Longitude: r.DeliveryLng,
	}
}

func (r createJobRequest) stops() []domain.JobStop {
	if len(r.Stops) == 0 {
		return nil
	}
	stops := make([]domain.JobStop, 0, len(r.Stops))
	for _, s := range r.Stops {
		stops = append(stops, s.toDomain())
	}
	return stops
}

func (r createJobRequest) initialNote() string {
	if value := strings.TrimSpace(r.Notes); value != "" {
		return value
	}
	return strings.TrimSpace(r.AdditionalNotes)
}

func (r createJobRequest) loadWeightKg() float64 {
	if r.LoadWeightKg != nil {
		return *r.LoadWeightKg
	}
	if r.CargoWeight != nil {
		return *r.CargoWeight
	}
	return 0
}

func (r createJobRequest) amountNgn() float64 {
	if r.Amount == nil {
		return 0
	}
	return *r.Amount
}

func (t timeWindowRequest) toDomain() (domain.JobTimeWindow, error) {
	pickupStart, err := parseTimeValue(t.PickupStart)
	if err != nil {
		return domain.JobTimeWindow{}, err
	}
	pickupEnd, err := parseTimeValue(t.PickupEnd)
	if err != nil {
		return domain.JobTimeWindow{}, err
	}
	dropoffStart, err := parseTimeValue(t.DropoffStart)
	if err != nil {
		return domain.JobTimeWindow{}, err
	}
	dropoffEnd, err := parseTimeValue(t.DropoffEnd)
	if err != nil {
		return domain.JobTimeWindow{}, err
	}

	return domain.JobTimeWindow{
		PickupStart:  pickupStart,
		PickupEnd:    pickupEnd,
		DropoffStart: dropoffStart,
		DropoffEnd:   dropoffEnd,
	}, nil
}

func parseTimeValue(value *string) (*time.Time, error) {
	if value == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil, nil
	}

	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		// HTML datetime-local inputs omit timezone information; accept them and normalize to UTC.
		parsed, err = time.ParseInLocation("2006-01-02T15:04", trimmed, time.Local)
		if err != nil {
			return nil, err
		}
	}
	parsedUTC := parsed.UTC()
	return &parsedUTC, nil
}

func (d driverShiftRequest) toDomain() (application.DriverShift, error) {
	start, err := parseTimeValue(d.Start)
	if err != nil {
		return application.DriverShift{}, err
	}
	end, err := parseTimeValue(d.End)
	if err != nil {
		return application.DriverShift{}, err
	}
	return application.DriverShift{Start: start, End: end}, nil
}

func (r routeLocationRequest) toDomain() application.RouteLocation {
	return application.RouteLocation{
		Label:     r.Label,
		Address:   r.Address,
		Latitude:  r.Latitude,
		Longitude: r.Longitude,
	}
}

func (v vehicleProfileRequest) toDomain() application.RouteVehicleProfile {
	return application.RouteVehicleProfile{
		VehicleID:        v.VehicleID,
		VehicleType:      v.VehicleType,
		CapacityWeightKg: v.CapacityWeightKg,
		CapacityVolumeM3: v.CapacityVolumeM3,
		AverageSpeedKPH:  v.AverageSpeedKPH,
	}
}

func firstNonEmptyDispatchValue(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func firstNonNilDispatchHeaderMedia(values ...*sendJobInstructionHeaderMediaRequest) *sendJobInstructionHeaderMediaRequest {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func normalizeDispatchHeaderMedia(value *sendJobInstructionHeaderMediaRequest) *application.JobInstructionHeaderMedia {
	if value == nil {
		return nil
	}
	return &application.JobInstructionHeaderMedia{
		Type:     strings.TrimSpace(value.Type),
		Link:     strings.TrimSpace(value.Link),
		ID:       strings.TrimSpace(value.ID),
		Filename: strings.TrimSpace(value.Filename),
	}
}

func normalizeDispatchButtonParameters(primary, alternate []sendJobInstructionButtonParameterRequest) []application.JobInstructionButtonParameter {
	selected := primary
	if len(selected) == 0 {
		selected = alternate
	}
	if len(selected) == 0 {
		return nil
	}

	normalized := make([]application.JobInstructionButtonParameter, 0, len(selected))
	for _, parameter := range selected {
		normalized = append(normalized, application.JobInstructionButtonParameter{
			Index:   parameter.Index,
			Type:    strings.TrimSpace(parameter.Type),
			Text:    strings.TrimSpace(parameter.Text),
			Payload: strings.TrimSpace(parameter.Payload),
		})
	}
	return normalized
}
