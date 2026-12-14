package dispatchhttp

import (
	"context"
	"log/slog"
	"sync"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
	"github.com/truckmoov/services-go/internal/dispatch/infrastructure"
)

const fleetLookupConcurrency = 8

// jobWithAssignments adds fleet display names; each is null when unassigned or fleet could not be read.
type jobWithAssignments struct {
	domain.Job
	AssignedDriverName   *string `json:"assigned_driver_name"`
	AssignedVehicleReg   *string `json:"assigned_vehicle_reg"`
	AssignedVehicleMake  *string `json:"assigned_vehicle_make"`
	AssignedVehicleModel *string `json:"assigned_vehicle_model"`
}

// enrichJobs looks each driver and vehicle up once, in parallel, so a page costs one round of fleet calls.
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
					slog.WarnContext(ctx, "fleet_driver_lookup_failed", "driver_id", id, "tenant_id", tenantID, "error", err)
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
					slog.WarnContext(ctx, "fleet_vehicle_lookup_failed", "vehicle_id", id, "tenant_id", tenantID, "error", err)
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
