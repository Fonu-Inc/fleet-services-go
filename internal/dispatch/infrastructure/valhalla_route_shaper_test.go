package infrastructure

import (
	"testing"

	"github.com/truckmoov/services-go/internal/dispatch/application"
)

func TestComposeAlternatives_MixesLegAlternatesWithTheMainRoute(t *testing.T) {
	leg := func(shape string, km, seconds float64) ValhallaRouteLeg {
		return ValhallaRouteLeg{Shape: shape, Summary: ValhallaRouteSummary{Length: km, Time: seconds}}
	}
	legs := []ValhallaRouteLeg{leg("a", 10, 600), leg("b", 20, 1200)}
	alternates := [][]ValhallaRouteLeg{{leg("a1", 12, 700), leg("a2", 15, 800)}, nil}

	got := composeAlternatives(legs, alternates, 3)

	if len(got) != 2 {
		t.Fatalf("want 2 alternatives, got %d", len(got))
	}
	if got[0].Shapes[0] != "a1" || got[0].Shapes[1] != "b" || got[0].DistanceKm != 32 || got[0].DurationSeconds != 1900 {
		t.Fatalf("first alternative %+v", got[0])
	}
	if got[1].Shapes[0] != "a2" || got[1].DistanceKm != 35 {
		t.Fatalf("second alternative %+v", got[1])
	}
}

func TestComposeAlternatives_NoneWhenNoLegHasOne(t *testing.T) {
	legs := []ValhallaRouteLeg{{Shape: "a"}}
	if got := composeAlternatives(legs, [][]ValhallaRouteLeg{nil}, 2); got != nil {
		t.Fatalf("want none, got %+v", got)
	}
}

func TestFastestFirst_PromotesAQuickerAlternative(t *testing.T) {
	preview := application.RoutePreview{Shapes: []string{"main"}, ShapeEncoding: "polyline6", DistanceKm: 764, DurationSeconds: 47400}
	got := fastestFirst(preview, []application.RouteOption{
		{Shapes: []string{"short"}, DistanceKm: 735, DurationSeconds: 46740},
		{Shapes: []string{"long"}, DistanceKm: 768, DurationSeconds: 48540},
	})
	if got.Shapes[0] != "short" || got.DistanceKm != 735 || got.ShapeEncoding != "polyline6" {
		t.Fatalf("main route %+v", got)
	}
	if len(got.Alternatives) != 2 || got.Alternatives[0].Shapes[0] != "main" || got.Alternatives[1].Shapes[0] != "long" {
		t.Fatalf("alternatives %+v", got.Alternatives)
	}
}
