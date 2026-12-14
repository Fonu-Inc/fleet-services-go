package dispatchhttp

import (
	"net/http"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/infrastructure"
	"github.com/truckmoov/services-go/pkg/activitylog"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type Handler struct {
	publishJobStatusUseCase   *application.PublishJobStatusChangedUseCase
	jobLifecycleUseCase       *application.JobLifecycleUseCase
	routingUseCase            *application.RoutingUseCase
	sendJobInstructionUseCase *application.SendJobInstructionUseCase
	activityPublisher         *activitylog.Publisher
	fleetClient               *infrastructure.FleetClient
	activeJobsMapUseCase      *application.ActiveJobsMapUseCase
	jobAttachmentUseCase      *application.JobAttachmentUseCase
	roadRouter                application.RoadRouter
	driverTripSecret          []byte

	createJobOfferUseCase    *application.CreateJobOfferUseCase
	acceptJobOfferUseCase    *application.AcceptJobOfferUseCase
	declineJobOfferUseCase   *application.DeclineJobOfferUseCase
	listJobOffersUseCase     *application.ListJobOffersUseCase
	activeJobCapacityUseCase *application.ActiveJobCapacityUseCase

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
}

func NewHandler(
	publishJobStatusUseCase *application.PublishJobStatusChangedUseCase,
	jobLifecycleUseCase *application.JobLifecycleUseCase,
	routingUseCase *application.RoutingUseCase,
	sendJobInstructionUseCase *application.SendJobInstructionUseCase,
	activityPublisher *activitylog.Publisher,
	fleetClient *infrastructure.FleetClient,
) *Handler {
	return &Handler{
		publishJobStatusUseCase:   publishJobStatusUseCase,
		jobLifecycleUseCase:       jobLifecycleUseCase,
		routingUseCase:            routingUseCase,
		sendJobInstructionUseCase: sendJobInstructionUseCase,
		activityPublisher:         activityPublisher,
		fleetClient:               fleetClient,
	}
}

// The With* builders are optional: a route whose use case was never attached answers 503.

func (h *Handler) WithActiveJobsMap(useCase *application.ActiveJobsMapUseCase) *Handler {
	h.activeJobsMapUseCase = useCase
	return h
}

func (h *Handler) WithJobAttachments(useCase *application.JobAttachmentUseCase) *Handler {
	h.jobAttachmentUseCase = useCase
	return h
}

func (h *Handler) WithRoadRouter(router application.RoadRouter) *Handler {
	h.roadRouter = router
	return h
}

func (h *Handler) WithDriverTripSecret(secret string) *Handler {
	h.driverTripSecret = []byte(secret)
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

func (h *Handler) RegisterRoutes(routes *httpx.Routes) {
	public := []httpx.Audience{httpx.Public}
	tenant := []httpx.Audience{httpx.Tenant}
	tenantOrService := []httpx.Audience{httpx.Tenant, httpx.Service}
	dispatch := httpx.On("tenant.dispatch")
	aggregator := httpx.On("tenant.aggregator")

	routes.HandleFunc("/dispatch/health", public, httpx.None(), h.health)
	routes.HandleFunc("/health", public, httpx.None(), h.health)
	routes.HandleFunc("/dispatch/docs", public, httpx.None(), h.docsUI)
	routes.HandleFunc("/dispatch/docs/openapi.json", public, httpx.None(), h.docsOpenAPI)
	routes.HandleFunc("/docs/dispatch", public, httpx.None(), h.docsUI)
	routes.HandleFunc("/docs/dispatch/openapi.json", public, httpx.None(), h.docsOpenAPI)
	routes.HandleFunc("/dispatch/driver-trips/", public, httpx.None(), h.driverTrip)

	routes.HandleFunc("/dispatch/jobs", tenantOrService, dispatch, notForOwnerOperators(h.jobsCollection))
	routes.HandleFunc("/dispatch/jobs/summary", tenant, dispatch, notForOwnerOperators(h.jobsSummary))
	routes.HandleFunc("/dispatch/jobs/map", tenantOrService, dispatch, notForOwnerOperators(h.activeJobsMap))
	routes.HandleFunc("/dispatch/jobs/", tenantOrService, dispatch, notForOwnerOperators(h.jobResource))
	routes.HandleFunc("/dispatch/jobs/status", tenant, dispatch, notForOwnerOperators(h.publishLegacyStatus))
	routes.HandleFunc("/dispatch/routes/optimize", tenant, httpx.On("tenant.dispatch").Feature("enable_ai_route_optimization"), notForOwnerOperators(h.optimizeRoute))
	routes.HandleFunc("/dispatch/routes/preview", tenant, dispatch, notForOwnerOperators(h.routePreview))
	routes.HandleFunc("/dispatch/routes/matrix", tenant, dispatch, notForOwnerOperators(h.routeMatrix))

	routes.HandleFunc("/dispatch/job-offers", tenant, dispatch, notForOwnerOperators(h.jobOffers))
	routes.HandleFunc("/dispatch/job-offers/", tenant, dispatch, notForOwnerOperators(h.respondToJobOffer))
	routes.HandleFunc("/dispatch/job-offers/capacity", tenant, dispatch, notForOwnerOperators(h.jobOfferCapacity))

	routes.HandleFunc("/dispatch/aggregator/summary", tenant, aggregator, notForOwnerOperators(h.aggregatorSummary))
	routes.HandleFunc("/dispatch/aggregator/operators", tenant, aggregator, notForOwnerOperators(h.aggregatorOperators))
	routes.HandleFunc("/dispatch/aggregator/operators/", tenant, aggregator, notForOwnerOperators(h.removeOperator))
	routes.HandleFunc("/dispatch/aggregator/invites/", tenant, aggregator, notForOwnerOperators(h.acceptAggregatorInvite))
	routes.HandleFunc("/dispatch/aggregator/sub-dispatch", tenant, aggregator, notForOwnerOperators(h.aggregatorSubDispatchQueue))
	routes.HandleFunc("/dispatch/aggregator/sub-dispatch/", tenant, aggregator, notForOwnerOperators(h.assignSubDispatchJob))
	routes.HandleFunc("/dispatch/aggregator/performance", tenant, aggregator, notForOwnerOperators(h.aggregatorPerformance))
	routes.HandleFunc("/dispatch/aggregator/top-operators", tenant, aggregator, notForOwnerOperators(h.aggregatorTopOperators))
	routes.HandleFunc("/dispatch/aggregator/ratings", tenant, aggregator, notForOwnerOperators(h.rateOperator))
	routes.HandleFunc("/dispatch/aggregator/settlements", tenant, aggregator, notForOwnerOperators(h.aggregatorSettlements))
	routes.HandleFunc("/dispatch/aggregator/settlements/", tenant, aggregator, notForOwnerOperators(h.paySettlement))
	routes.HandleFunc("/dispatch/aggregator/activity", tenant, aggregator, notForOwnerOperators(h.aggregatorActivity))
	routes.HandleFunc("/dispatch/aggregator/compliance-snapshot", tenant, aggregator, notForOwnerOperators(h.aggregatorComplianceSnapshot))
}

func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteSuccess(w, http.StatusOK, "ok", map[string]any{"service": "dispatch"})
}
