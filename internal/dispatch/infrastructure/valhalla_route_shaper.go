package infrastructure

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"

	"github.com/truckmoov/services-go/internal/dispatch/application"
)

type ValhallaRouteShaper struct {
	client *ValhallaClient
}

func NewValhallaRouteShaper(client *ValhallaClient) *ValhallaRouteShaper {
	return &ValhallaRouteShaper{client: client}
}

func valhallaLocations(points []application.RoutePoint) []ValhallaLocStruct {
	locations := make([]ValhallaLocStruct, 0, len(points))
	for _, point := range points {
		locations = append(locations, ValhallaLocStruct{Lat: point.Latitude, Lon: point.Longitude})
	}
	return locations
}

func (s *ValhallaRouteShaper) RouteShape(
	ctx context.Context,
	points []application.RoutePoint,
) (string, string, error) {
	return s.client.RouteShape(ctx, valhallaLocations(points))
}

// Preview and Matrix serve routes a client plans before any job exists.
func (s *ValhallaRouteShaper) Preview(
	ctx context.Context,
	points []application.RoutePoint,
	alternatives int,
) (application.RoutePreview, error) {
	locations := valhallaLocations(points)
	legs, summary, err := s.client.RouteLegs(ctx, locations)
	if err != nil {
		return application.RoutePreview{}, err
	}
	primary := routeOption(legs)
	if len(primary.Shapes) == 0 {
		return application.RoutePreview{}, fmt.Errorf("valhalla route response carried no geometry")
	}
	preview := application.RoutePreview{
		Shapes:          primary.Shapes,
		ShapeEncoding:   "polyline6",
		DistanceKm:      summary.Length,
		DurationSeconds: int64(math.Round(summary.Time)),
	}
	if alternatives <= 0 || len(legs) != len(locations)-1 {
		return preview, nil
	}
	legAlternates := make([][]ValhallaRouteLeg, len(legs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range legs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			found, err := s.client.LegAlternates(ctx, locations[i], locations[i+1], alternatives)
			if err != nil {
				// Alternatives are extra; the route itself still stands.
				slog.Warn("route_preview_alternates_failed", "leg", i, "error", err)
				return
			}
			legAlternates[i] = found
		}(i)
	}
	wg.Wait()
	return fastestFirst(preview, composeAlternatives(legs, legAlternates, alternatives)), nil
}

// fastestFirst makes the quickest drive the preview's main route. Valhalla's own pick weighs
// road class as well as time, so a per-leg alternate can beat it on both time and distance.
func fastestFirst(preview application.RoutePreview, alternatives []application.RouteOption) application.RoutePreview {
	options := append([]application.RouteOption{{
		Shapes:          preview.Shapes,
		DistanceKm:      preview.DistanceKm,
		DurationSeconds: preview.DurationSeconds,
	}}, alternatives...)
	sort.SliceStable(options, func(i, j int) bool { return options[i].DurationSeconds < options[j].DurationSeconds })
	preview.Shapes = options[0].Shapes
	preview.DistanceKm = options[0].DistanceKm
	preview.DurationSeconds = options[0].DurationSeconds
	preview.Alternatives = options[1:]
	if len(preview.Alternatives) == 0 {
		preview.Alternatives = nil
	}
	return preview
}

// composeAlternatives builds whole routes from per-leg alternates: route k drives leg i
// by its k-th alternate where one exists and by the main route elsewhere.
func composeAlternatives(legs []ValhallaRouteLeg, legAlternates [][]ValhallaRouteLeg, n int) []application.RouteOption {
	var options []application.RouteOption
	for k := 0; k < n; k++ {
		route := make([]ValhallaRouteLeg, len(legs))
		differs := false
		for i, leg := range legs {
			route[i] = leg
			if k < len(legAlternates[i]) {
				route[i] = legAlternates[i][k]
				differs = true
			}
		}
		if !differs {
			break
		}
		options = append(options, routeOption(route))
	}
	return options
}

func routeOption(legs []ValhallaRouteLeg) application.RouteOption {
	option := application.RouteOption{Shapes: make([]string, 0, len(legs))}
	var seconds float64
	for _, leg := range legs {
		if leg.Shape != "" {
			option.Shapes = append(option.Shapes, leg.Shape)
		}
		option.DistanceKm += leg.Summary.Length
		seconds += leg.Summary.Time
	}
	option.DurationSeconds = int64(math.Round(seconds))
	return option
}

func (s *ValhallaRouteShaper) Matrix(ctx context.Context, points []application.RoutePoint) (application.RouteMatrix, error) {
	km, seconds, err := s.client.DistanceMatrix(ctx, valhallaLocations(points))
	if err != nil {
		return application.RouteMatrix{}, err
	}
	return application.RouteMatrix{DistancesKm: km, DurationsSeconds: seconds}, nil
}

// RouteEstimate returns the duration and distance Valhalla plans for the drive
// from its road speeds; no live traffic is applied. Used to work out how much
// of a late delivery the route itself explains.
func (s *ValhallaRouteShaper) RouteEstimate(
	ctx context.Context,
	points []application.RoutePoint,
) (int64, float64, error) {
	return s.client.RouteEstimate(ctx, valhallaLocations(points))
}
