package infrastructure

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/metadata"

	solverv1 "github.com/truckmoov/services-go/api/proto/gen/proto/solver/v1"
	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

func TestSolverRouteOptimizer_WithAuth_AttachesBearerToken(t *testing.T) {
	o := &SolverRouteOptimizer{authToken: "shared-secret"}
	ctx := o.withAuth(context.Background())

	md, ok := metadata.FromOutgoingContext(ctx)
	if !ok {
		t.Fatal("expected outgoing metadata to be set")
	}
	got := md.Get("authorization")
	if len(got) != 1 || got[0] != "Bearer shared-secret" {
		t.Fatalf("expected authorization metadata %q, got %v", "Bearer shared-secret", got)
	}
}

func TestSolverRouteOptimizer_WithAuth_NoTokenLeavesContextUnchanged(t *testing.T) {
	o := &SolverRouteOptimizer{authToken: ""}
	ctx := context.Background()
	result := o.withAuth(ctx)

	if _, ok := metadata.FromOutgoingContext(result); ok {
		t.Fatal("expected no outgoing metadata when authToken is empty")
	}
}

func TestBuildRoutePlanFromSolution_IncludesTurnByTurnManeuvers(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/route" {
				t.Fatalf("unexpected path %s", r.URL.Path)
			}

			rawJSON := r.URL.Query().Get("json")
			decodedJSON, err := url.QueryUnescape(rawJSON)
			if err != nil {
				t.Fatalf("unescape query json: %v", err)
			}

			if strings.Contains(decodedJSON, `"alternates":2`) {
				body, err := json.Marshal(map[string]any{
					"trip": map[string]any{
						"summary": map[string]any{"time": 1128, "length": 10.85},
						"legs": []map[string]any{
							{"summary": map[string]any{"time": 1128, "length": 10.85}, "shape": "primary-leg-shape"},
						},
					},
					"alternates": []map[string]any{
						{
							"trip": map[string]any{
								"summary": map[string]any{"time": 1200, "length": 11.2},
								"legs": []map[string]any{
									{"summary": map[string]any{"time": 1200, "length": 11.2}, "shape": "alt-shape-1"},
								},
							},
						},
						{
							"trip": map[string]any{
								"summary": map[string]any{"time": 1250, "length": 11.6},
								"legs": []map[string]any{
									{"summary": map[string]any{"time": 1250, "length": 11.6}, "shape": "alt-shape-2"},
								},
							},
						},
					},
				})
				if err != nil {
					t.Fatalf("marshal alternate response: %v", err)
				}

				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(string(body))),
					Request:    r,
				}, nil
			}

			body, err := json.Marshal(map[string]any{
				"trip": map[string]any{
					"summary": map[string]any{
						"time":   4948,
						"length": 60.57,
					},
					"legs": []map[string]any{
						{
							"summary": map[string]any{"time": 1128, "length": 10.85},
							"shape":   "abc123",
							"maneuvers": []map[string]any{
								{"type": 1, "instruction": "Head west.", "time": 60, "length": 0.2, "travel_mode": "drive", "travel_type": "truck"},
								{"type": 10, "instruction": "Turn right onto Ikeja Road.", "time": 1068, "length": 10.65, "street_names": []string{"Ikeja Road"}, "travel_mode": "drive", "travel_type": "truck"},
							},
						},
						{
							"summary": map[string]any{"time": 1653, "length": 21.98},
							"shape":   "def456",
							"maneuvers": []map[string]any{
								{"type": 8, "instruction": "Continue to Apapa.", "time": 1653, "length": 21.98, "travel_mode": "drive", "travel_type": "truck"},
							},
						},
						{
							"summary": map[string]any{"time": 1077, "length": 12.67},
							"shape":   "ghi789",
							"maneuvers": []map[string]any{
								{"type": 15, "instruction": "Turn left toward Victoria Island.", "time": 1077, "length": 12.67, "travel_mode": "drive", "travel_type": "truck"},
							},
						},
						{
							"summary": map[string]any{"time": 1090, "length": 15.07},
							"shape":   "jkl012",
							"maneuvers": []map[string]any{
								{"type": 4, "instruction": "You have arrived at Yaba.", "time": 1090, "length": 15.07, "travel_mode": "drive", "travel_type": "truck"},
							},
						},
					},
				},
			})
			if err != nil {
				t.Fatalf("marshal response: %v", err)
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(string(body))),
				Request:    r,
			}, nil
		}),
	}

	departure := time.Date(2026, 4, 5, 8, 0, 0, 0, time.UTC)
	cmd := application.OptimizeRouteCommand{
		Vehicle: application.RouteVehicleProfile{
			VehicleID:   "veh-2",
			VehicleType: "van",
		},
		Jobs: []domain.Job{
			{
				ID:      "job-a",
				Pickup:  domain.JobStop{Address: "Apapa", Latitude: ptrFloat(6.45), Longitude: ptrFloat(3.36)},
				Dropoff: domain.JobStop{Address: "Victoria Island", Latitude: ptrFloat(6.4281), Longitude: ptrFloat(3.4219)},
			},
			{
				ID:      "job-b",
				Pickup:  domain.JobStop{Address: "Ikeja", Latitude: ptrFloat(6.6018), Longitude: ptrFloat(3.3515)},
				Dropoff: domain.JobStop{Address: "Yaba", Latitude: ptrFloat(6.5095), Longitude: ptrFloat(3.3711)},
			},
		},
	}
	built, err := buildSolverRequestData(application.RouteLocation{
		Address:   "Ojota",
		Latitude:  6.5841,
		Longitude: 3.3792,
	}, cmd.Jobs)
	if err != nil {
		t.Fatalf("build solver request data: %v", err)
	}
	nodeRefs := built.nodes

	resp := &solverv1.PDPSolution{
		Status: solverv1.SolveStatus_SUCCESS,
		OrderedStops: []*solverv1.Stop{
			{Index: 3, JobId: "job-b"},
			{Index: 1, JobId: "job-a"},
			{Index: 2, JobId: "job-a"},
			{Index: 4, JobId: "job-b"},
		},
	}

	plan, err := buildRoutePlanFromSolution(
		context.Background(),
		departure,
		cmd,
		nodeRefs,
		resp,
		NewValhallaClientWithConfig("http://valhalla.test", client),
	)
	if err != nil {
		t.Fatalf("build route plan from solution: %v", err)
	}

	if len(plan.OrderedSteps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(plan.OrderedSteps))
	}
	if len(plan.OrderedSteps[0].Maneuvers) != 2 {
		t.Fatalf("expected maneuvers on first step, got %+v", plan.OrderedSteps[0].Maneuvers)
	}
	if got := plan.OrderedSteps[0].Shape; got != "abc123" {
		t.Fatalf("unexpected first step shape %q", got)
	}
	if got := len(plan.OrderedSteps[0].AlternateShapes); got != 2 {
		t.Fatalf("expected 2 alternate shapes, got %d", got)
	}
	if got := plan.OrderedSteps[0].AlternateShapes[0]; got != "alt-shape-1" {
		t.Fatalf("unexpected first alternate shape %q", got)
	}
	if got := len(plan.AlternateRoutes); got != 2 {
		t.Fatalf("expected 2 alternate routes, got %d", got)
	}
	if got := plan.AlternateRoutes[0].OrderedSteps[0].Shape; got != "alt-shape-1" {
		t.Fatalf("unexpected alternate route step shape %q", got)
	}
	if got := plan.AlternateRoutes[1].OrderedSteps[0].Shape; got != "alt-shape-2" {
		t.Fatalf("unexpected second alternate route step shape %q", got)
	}
	if got := plan.OrderedSteps[0].Maneuvers[1].Instruction; got != "Turn right onto Ikeja Road." {
		t.Fatalf("unexpected first step maneuver instruction %q", got)
	}
	if got := plan.OrderedSteps[3].Maneuvers[0].Instruction; got != "You have arrived at Yaba." {
		t.Fatalf("unexpected last step maneuver instruction %q", got)
	}
	if plan.TotalDistanceKm != 60.57 {
		t.Fatalf("expected total distance 60.57, got %.2f", plan.TotalDistanceKm)
	}
	if plan.TotalDurationSeconds != 4948 {
		t.Fatalf("expected total duration 4948, got %d", plan.TotalDurationSeconds)
	}
}

func ptrFloat(v float64) *float64 {
	return &v
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestBuildSolverRequestData_RoutesInBetweenStopsInsideTheJob(t *testing.T) {
	at := func(lat, lng float64) (*float64, *float64) { return &lat, &lng }
	stop := func(address, kind, group string, lat, lng float64) domain.JobStop {
		la, lo := at(lat, lng)
		return domain.JobStop{Address: address, Kind: kind, Group: group, Latitude: la, Longitude: lo}
	}
	job := domain.Job{
		ID:      "job-1",
		Pickup:  stop("Lagos", "", "", 6.45, 3.36),
		Dropoff: stop("Abuja", "", "", 9.06, 7.49),
		Stops: []domain.JobStop{
			stop("Ibadan", "pickup", "a", 7.38, 3.88),
			stop("Ogbomosho", "pickup", "b", 8.13, 4.25),
			stop("Lokoja", "delivery", "a", 7.80, 6.74),
			stop("Ilorin", "delivery", "b", 8.50, 4.55),
			stop("Ore", "", "", 6.75, 4.88),
		},
	}

	built, err := buildSolverRequestData(application.RouteLocation{Latitude: 6.5, Longitude: 3.3}, []domain.Job{job})
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	if len(built.nodes) != 8 {
		t.Fatalf("want origin + 7 stops, got %d nodes", len(built.nodes))
	}
	addressAt := func(i int32) string { return built.nodes[i].location.Address }
	var pairs []string
	for _, j := range built.jobs {
		pairs = append(pairs, addressAt(j.PickupIndex)+">"+addressAt(j.DeliveryIndex))
	}
	if strings.Join(pairs, ",") != "Ibadan>Lokoja,Ogbomosho>Ilorin,Lagos>Abuja" {
		t.Fatalf("pairs %v", pairs)
	}
	if len(built.visits) != 1 || addressAt(built.visits[0].Index) != "Ore" {
		t.Fatalf("visits %+v", built.visits)
	}
	if len(built.precedences) != 10 {
		t.Fatalf("want every in-between stop after Lagos and before Abuja, got %d precedences", len(built.precedences))
	}
	for _, p := range built.precedences {
		if addressAt(p.BeforeIndex) != "Lagos" && addressAt(p.AfterIndex) != "Abuja" {
			t.Fatalf("unexpected precedence %s>%s", addressAt(p.BeforeIndex), addressAt(p.AfterIndex))
		}
	}
}
