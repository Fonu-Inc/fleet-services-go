package dispatchhttp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/domain"
	"github.com/truckmoov/services-go/internal/dispatch/infrastructure"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
)

func scopedDispatchServer(t *testing.T, wrap func(http.Handler) http.Handler) http.Handler {
	t.Helper()
	clock := fixedDispatchClock{now: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}
	ids := &sequenceDispatchID{}
	repository := infrastructure.NewInMemoryJobRepository()
	for _, job := range []struct{ id, vehicle string }{{"j-a", "v-a"}, {"j-b", "v-b"}, {"j-fleet", "v-fleet"}, {"j-pool", ""}} {
		status := domain.StatusAssigned
		if job.vehicle == "" {
			status = domain.StatusCreated
		}
		if err := repository.Save(domain.Job{
			ID: job.id, TenantID: "default", Status: status, AssignedVehicleID: job.vehicle, AssignedDriverID: "d-" + job.id,
			Pickup: domain.JobStop{Address: "Apapa"}, Dropoff: domain.JobStop{Address: "Lekki"}, CreatedAt: clock.now, UpdatedAt: clock.now,
		}); err != nil {
			t.Fatalf("seed job: %v", err)
		}
	}
	publish := application.NewPublishJobStatusChangedUseCase(&fakeJobStatusPublisher{}, clock, ids, "default")
	lifecycle := application.NewJobLifecycleUseCase(repository, publish, &fakeDriverInstructionNotifier{}, clock, ids, "default")
	handler := NewHandler(publish, lifecycle, application.NewRoutingUseCase(repository, clock, "default"), nil, nil, nil).
		WithActiveJobsMap(application.NewActiveJobsMapUseCase(repository, clock, "default", 0, nil))

	mux := http.NewServeMux()
	handler.RegisterRoutes(httpx.NewRoutes(mux, false, nil, nil))
	var server http.Handler = mux
	if wrap != nil {
		server = wrap(server)
	}
	return httpx.WithAuthContext(server, identity.SharedSecretVerifier("replace-me"))
}

func bearerFor(subject, role string) map[string]string {
	payload := fmt.Sprintf(`{"sub":"%s","email":"%s@example.com","role":"%s","tenantId":"default","exp":%d}`, subject, subject, role, time.Now().Add(time.Hour).Unix())
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, []byte("replace-me"))
	_, _ = mac.Write([]byte(encoded))
	return map[string]string{"Authorization": "Bearer " + encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))}
}

func listedJobIDs(t *testing.T, server http.Handler, auth map[string]string) []string {
	t.Helper()
	res := dispatchRequestWithHeaders(t, server, http.MethodGet, "/dispatch/jobs", "", auth)
	if res.Code != http.StatusOK {
		t.Fatalf("list jobs: %d %s", res.Code, res.Body.String())
	}
	var jobs []domain.Job
	decodeData(t, res.Body.Bytes(), &jobs)
	ids := make([]string, 0, len(jobs))
	for _, job := range jobs {
		ids = append(ids, job.ID)
	}
	slices.Sort(ids)
	return ids
}

func organisationTypeFromAuth(t *testing.T, organizationType string) func(http.Handler) http.Handler {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": identity.Access{UserID: "oo-a", Active: true, OrganizationType: organizationType}})
	}))
	t.Cleanup(auth.Close)
	client := identity.NewAccessClient(auth.URL, identity.NewCaller("dispatch", identity.NewServiceTokens("dispatch", t.TempDir(), "dev"), ""))
	return func(next http.Handler) http.Handler { return httpx.WithCurrentAccess(next, client) }
}

func TestOwnerOperatorsHaveNoDispatchAtAll(t *testing.T) {
	calls := []struct{ method, path, body string }{
		{http.MethodGet, "/dispatch/jobs", ""},
		{http.MethodPost, "/dispatch/jobs", `{"job_id":"j-own","pickupLocation":"Apapa","deliveryLocation":"Lekki"}`},
		{http.MethodGet, "/dispatch/jobs/summary", ""},
		{http.MethodGet, "/dispatch/jobs/map", ""},
		{http.MethodGet, "/dispatch/jobs/j-a", ""},
		{http.MethodPost, "/dispatch/jobs/j-a/assign", `{"driver_id":"d-1","vehicle_id":"v-a"}`},
		{http.MethodPost, "/dispatch/jobs/status", `{"job_id":"j-a","new_status":"en_route"}`},
		{http.MethodPost, "/dispatch/routes/optimize", `{"job_ids":["j-a"],"origin":{"latitude":6.4,"longitude":3.4}}`},
		{http.MethodGet, "/dispatch/job-offers", ""},
		{http.MethodGet, "/dispatch/aggregator/summary", ""},
	}
	for _, server := range []http.Handler{scopedDispatchServer(t, nil), scopedDispatchServer(t, organisationTypeFromAuth(t, "owner_operator"))} {
		for _, call := range calls {
			res := dispatchRequestWithHeaders(t, server, call.method, call.path, call.body, bearerFor("oo-a", "OWNER_OPERATOR"))
			if res.Code != http.StatusNotFound {
				t.Fatalf("%s %s: expected 404, got %d %s", call.method, call.path, res.Code, res.Body.String())
			}
		}
	}
}

func TestAnAdminIsRecordedAsTheJobCreator(t *testing.T) {
	server := scopedDispatchServer(t, nil)
	admin := bearerFor("staff-1", "ENTERPRISE_ADMIN")

	res := dispatchRequestWithHeaders(t, server, http.MethodPost, "/dispatch/jobs", `{"job_id":"j-admin","pickupLocation":"Apapa","deliveryLocation":"Lekki"}`, admin)
	if res.Code != http.StatusCreated {
		t.Fatalf("create job: expected 201, got %d %s", res.Code, res.Body.String())
	}
	if job := decodeJobBody(t, res.Body.Bytes()); job.CreatedBy == nil || *job.CreatedBy != "staff-1" {
		t.Fatalf("expected created_by staff-1, got %v", job.CreatedBy)
	}
}

func TestAdminsAndDispatchersStillSeeTheWholeTenant(t *testing.T) {
	server := scopedDispatchServer(t, nil)
	everyJob := []string{"j-a", "j-b", "j-fleet", "j-pool"}

	for _, role := range []string{"ENTERPRISE_ADMIN", "DISPATCHER"} {
		auth := bearerFor("staff-1", role)
		if got := listedJobIDs(t, server, auth); !slices.Equal(got, everyJob) {
			t.Fatalf("%s: expected every job, got %v", role, got)
		}
		if res := dispatchRequestWithHeaders(t, server, http.MethodGet, "/dispatch/jobs/j-b", "", auth); res.Code != http.StatusOK {
			t.Fatalf("%s: expected 200 on j-b, got %d", role, res.Code)
		}
	}
}
