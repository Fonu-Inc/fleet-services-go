package valhalla

import (
	"context"
	"sort"
	"strings"
)

type LocateEdgeInfo struct {
	Names []string `json:"names"`
	Shape string   `json:"shape"`
}

type LocateEdge struct {
	Distance float64        `json:"distance"`
	EdgeInfo LocateEdgeInfo `json:"edge_info"`
}

type Administrative struct {
	Country   string `json:"country"`
	State     string `json:"state"`
	ISO3166_2 string `json:"iso_3166-2"`
	TimeZone  string `json:"time_zone_name"`
}

type LocateNode struct {
	Administrative *Administrative `json:"administrative"`
}

// Location is one input point of a verbose /locate; Edges and Nodes are null when no road is near.
type Location struct {
	Edges []LocateEdge `json:"edges"`
	Nodes []LocateNode `json:"nodes"`
}

type locatePoint struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Locate returns one Location per point, in order.
func (c *Client) Locate(ctx context.Context, points []LatLon) ([]Location, error) {
	locations := make([]locatePoint, len(points))
	for i, p := range points {
		locations[i] = locatePoint{Lat: p.Lat, Lon: p.Lon}
	}
	var result []Location
	err := c.post(ctx, "locate", map[string]any{
		"verbose":   true,
		"locations": locations,
		"costing":   "auto",
	}, &result)
	return result, err
}

func (l Location) byDistance() []LocateEdge {
	edges := make([]LocateEdge, len(l.Edges))
	copy(edges, l.Edges)
	sort.SliceStable(edges, func(i, j int) bool { return edges[i].Distance < edges[j].Distance })
	return edges
}

// NearestStreet is the first name of the closest edge that has one, and that edge, else the closest edge.
func (l Location) NearestStreet() (string, *LocateEdge) {
	edges := l.byDistance()
	for i := range edges {
		for _, name := range edges[i].EdgeInfo.Names {
			if name = strings.TrimSpace(name); name != "" {
				return name, &edges[i]
			}
		}
	}
	if len(edges) > 0 {
		return "", &edges[0]
	}
	return "", nil
}

func (l Location) State() string {
	for _, node := range l.Nodes {
		if node.Administrative == nil {
			continue
		}
		// Tiles built without admin data report the state as "None".
		if state := strings.TrimSpace(node.Administrative.State); state != "" && state != "None" {
			return state
		}
	}
	return ""
}

// EdgeEnd is a node at one end of the edge; locating it returns that node's administrative area.
func (e LocateEdge) EdgeEnd() (LatLon, bool) {
	shape, err := DecodePolyline6(e.EdgeInfo.Shape)
	if err != nil || len(shape) == 0 {
		return LatLon{}, false
	}
	return shape[0], true
}

// PlaceLabel reads "Street, State", or whichever of the two is known.
func PlaceLabel(street, state string) string {
	switch {
	case street != "" && state != "":
		return street + ", " + state
	case street != "":
		return street
	default:
		return state
	}
}
