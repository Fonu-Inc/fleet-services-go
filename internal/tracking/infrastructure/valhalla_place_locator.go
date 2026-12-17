package infrastructure

import (
	"context"
	"fmt"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/pkg/valhalla"
)

type ValhallaPlaceLocator struct {
	client *valhalla.Client
}

func NewValhallaPlaceLocator(client *valhalla.Client) *ValhallaPlaceLocator {
	return &ValhallaPlaceLocator{client: client}
}

// PlaceLabels names each point "Street, State". A point that lands mid-road has no node and so
// no state; the street's end node is located in a second call to find it.
func (l *ValhallaPlaceLocator) PlaceLabels(ctx context.Context, keys []application.PlaceKey) ([]string, error) {
	points := make([]valhalla.LatLon, len(keys))
	for i, k := range keys {
		points[i] = valhalla.LatLon{Lat: k.Lat(), Lon: k.Lng()}
	}
	located, err := l.client.Locate(ctx, points)
	if err != nil {
		return nil, err
	}
	if len(located) != len(keys) {
		return nil, fmt.Errorf("valhalla locate returned %d locations for %d points", len(located), len(keys))
	}

	streets := make([]string, len(keys))
	states := make([]string, len(keys))
	var ends []valhalla.LatLon
	var endOf []int
	for i, loc := range located {
		street, edge := loc.NearestStreet()
		streets[i], states[i] = street, loc.State()
		if states[i] != "" || edge == nil {
			continue
		}
		if end, ok := edge.EdgeEnd(); ok {
			ends = append(ends, end)
			endOf = append(endOf, i)
		}
	}
	if len(ends) > 0 {
		atEnds, err := l.client.Locate(ctx, ends)
		if err != nil {
			return nil, err
		}
		for j, loc := range atEnds {
			if j < len(endOf) {
				states[endOf[j]] = loc.State()
			}
		}
	}

	labels := make([]string, len(keys))
	for i := range keys {
		labels[i] = valhalla.PlaceLabel(streets[i], states[i])
	}
	return labels, nil
}
