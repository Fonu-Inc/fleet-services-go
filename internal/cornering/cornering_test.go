package cornering

import (
	"math"
	"testing"
	"time"

	"github.com/truckmoov/services-go/pkg/valhalla"
)

func TestLateralGIsVSquaredOverR(t *testing.T) {
	// 36 km/h is 10 m/s; 100 / 20 m = 5 m/s² = 0.51 g.
	if g := lateralG(36, 20); math.Abs(g-0.5099) > 0.001 {
		t.Fatalf("lateralG(36, 20) = %.4f", g)
	}
	if g := lateralG(50, 0); g != 0 {
		t.Fatalf("zero radius should read 0, got %v", g)
	}
}

func TestFitCircleRecoversRadius(t *testing.T) {
	for _, r := range []float64{12, 25, 60} {
		_, got, ok := fitCircle(arc(origin, r, 30, 200, 12))
		if !ok || math.Abs(got-r) > 0.05 {
			t.Fatalf("radius %v: got %v ok=%v", r, got, ok)
		}
	}
	line := []point{origin, offset(origin, 10, 0), offset(origin, 20, 0), offset(origin, 30, 0)}
	if _, _, ok := fitCircle(line); ok {
		t.Fatal("collinear points must not fit a circle")
	}
}

func TestTightestArcOnSampledCurve(t *testing.T) {
	for _, r := range []float64{20, 40, 150} {
		pts := arc(origin, r, 0, 120, 25)
		road := newPath(pts)
		got, _, _, ok := road.tightestArc(0, road.length(), 15)
		if !ok || math.Abs(got-r)/r > 0.02 {
			t.Fatalf("radius %v: got %.2f ok=%v", r, got, ok)
		}
		turn, _ := road.headingChange(0, road.length())
		if math.Abs(math.Abs(turn)-120) > 6 {
			t.Fatalf("radius %v: heading change %.1f, want about 120", r, turn)
		}
	}
}

func TestPolyline6RoundTrip(t *testing.T) {
	in := []valhalla.LatLon{{Lat: 6.524379, Lon: 3.379206}, {Lat: 6.5245, Lon: 3.3801}, {Lat: -1.000001, Lon: 179.999999}}
	out, err := valhalla.DecodePolyline6(valhalla.EncodePolyline6(in))
	if err != nil || len(out) != len(in) {
		t.Fatalf("decode: %v %v", out, err)
	}
	for i := range in {
		if math.Abs(in[i].Lat-out[i].Lat) > 1e-6 || math.Abs(in[i].Lon-out[i].Lon) > 1e-6 {
			t.Fatalf("point %d: %v != %v", i, in[i], out[i])
		}
	}
	if _, err := valhalla.DecodePolyline6("_"); err == nil {
		t.Fatal("truncated polyline must fail")
	}
}

func TestSignedTurnWrapsAroundNorth(t *testing.T) {
	if d := signedTurnDeg(350, 20); math.Abs(d-30) > 1e-9 {
		t.Fatalf("350→20 = %v", d)
	}
	if d := signedTurnDeg(20, 350); math.Abs(d+30) > 1e-9 {
		t.Fatalf("20→350 = %v", d)
	}
}

// drive places fixes every 5 s along a shape at a steady speed, with the road's heading as the device heading.
func drive(shape []point, kph float64, startM float64) []Fix {
	road := newPath(shape)
	step := kph / 3.6 * 5
	var fixes []Fix
	for i, d := 0, startM; d <= road.length(); i, d = i+1, d+step {
		f := fixAt(i, road.at(d), kph)
		f.Heading, f.HasHeading = road.head[road.segmentAt(d)], true
		fixes = append(fixes, f)
	}
	return fixes
}

func feed(fixes []Fix, cfg TriggerConfig) []*TurnRequest {
	w := &window{}
	var reqs []*TurnRequest
	for _, f := range fixes {
		if r := w.add(f, cfg); r != nil {
			reqs = append(reqs, r)
		}
	}
	return reqs
}

func straight(from point, headingDeg, lengthM float64, n int) []point {
	pts := make([]point, n)
	for i := range n {
		d := lengthM * float64(i) / float64(n-1)
		pts[i] = offset(from, d*math.Sin(radians(headingDeg)), d*math.Cos(radians(headingDeg)))
	}
	return pts
}

func join(parts ...[]point) []point {
	var out []point
	for i, p := range parts {
		if i > 0 {
			p = p[1:]
		}
		out = append(out, p...)
	}
	return out
}

func curveRoad(r float64) []point {
	center := offset(origin, r, 200)
	west := offset(center, -r, 0)
	approach := straight(offset(west, 0, -200), 0, 200, 9)
	bend := arc(center, r, 270, 360, 21)
	north := bend[len(bend)-1]
	exit := straight(north, 90, 200, 9)
	return join(approach, bend, exit)
}

func TestTriggerOnlyOnFastCourseChange(t *testing.T) {
	road := curveRoad(40)
	if reqs := feed(drive(road, 50, 0), testTrigger); len(reqs) != 1 {
		t.Fatalf("one bend should send one request, got %d", len(reqs))
	}
	if reqs := feed(drive(road, 10, 0), testTrigger); len(reqs) != 0 {
		t.Fatalf("a crawl round a bend is not a candidate, got %d", len(reqs))
	}
	line := straight(origin, 0, 600, 20)
	if reqs := feed(drive(line, 60, 0), testTrigger); len(reqs) != 0 {
		t.Fatalf("a straight road sends nothing, got %d", len(reqs))
	}
}

func TestTriggerWaitsForTheFixAfterTheTurn(t *testing.T) {
	fixes := drive(curveRoad(40), 50, 0)
	w := &window{}
	var at int
	for i, f := range fixes {
		if r := w.add(f, testTrigger); r != nil {
			at = i
			if r.Fixes[len(r.Fixes)-1].Time != f.Time || r.Trigger != len(r.Fixes)-2 {
				t.Fatalf("request should end on the fix after the trigger: trigger=%d len=%d", r.Trigger, len(r.Fixes))
			}
		}
	}
	if at == 0 {
		t.Fatal("no request")
	}
}

func TestTriggerKeepsALongTurnAsOneRequest(t *testing.T) {
	// A full loop at 30 km/h turns about 40° every 5 s for several fixes.
	center := offset(origin, 0, 100)
	ring := arc(center, 30, 270, 270+330, 60)
	loop := join(straight(offset(center, -30, -150), 0, 150, 6), ring, straight(ring[len(ring)-1], 330+90, 300, 10))
	reqs := feed(drive(loop, 30, 0), TriggerConfig{WindowSize: 10, MinTurnDeg: 25, MinSpeedKPH: 15, MaxExtensions: 3, MaxGap: 30 * time.Second})
	if len(reqs) != 1 {
		t.Fatalf("a long turn should be one request, got %d", len(reqs))
	}
}

func TestWindowSortsLateFixesWithoutTriggering(t *testing.T) {
	w := &window{}
	a := fixAt(0, origin, 40)
	b := fixAt(1, offset(origin, 0, 55), 40)
	c := fixAt(2, offset(origin, 0, 110), 40)
	w.add(a, testTrigger)
	w.add(c, testTrigger)
	if r := w.add(b, testTrigger); r != nil {
		t.Fatal("a late fix must not trigger")
	}
	if len(w.fixes) != 3 || !w.fixes[1].Time.Equal(b.Time) {
		t.Fatalf("late fix not slotted in order: %+v", w.fixes)
	}
	w.add(b, testTrigger)
	if len(w.fixes) != 3 {
		t.Fatal("a duplicate fix must be dropped")
	}
}

func TestWindowResetsAfterAGap(t *testing.T) {
	w := &window{}
	w.add(fixAt(0, origin, 40), testTrigger)
	w.add(fixAt(1, offset(origin, 0, 55), 40), testTrigger)
	late := fixAt(20, offset(origin, 0, 900), 40)
	w.add(late, testTrigger)
	if len(w.fixes) != 1 {
		t.Fatalf("a long silence should start a new window, have %d fixes", len(w.fixes))
	}
}

func evaluateDrive(t *testing.T, shape []point, edges []edgeSpec, kph float64) (Detection, Outcome) {
	t.Helper()
	reqs := feed(drive(shape, kph, 0), testTrigger)
	if len(reqs) != 1 {
		t.Fatalf("want one turn request, got %d", len(reqs))
	}
	return Evaluate(*reqs[0], traceFor(shape, edges, reqs[0].Fixes), testDetect, testTrigger.MinSpeedKPH)
}

func TestEvaluateCurveUsesMatchedRadius(t *testing.T) {
	shape := curveRoad(40)
	d, outcome := evaluateDrive(t, shape, []edgeSpec{{from: 0, to: len(shape) - 1, roadClass: "primary"}}, 50)
	if outcome != OutcomeDetected || d.Method != MethodCurve {
		t.Fatalf("outcome %s method %s", outcome, d.Method)
	}
	if math.Abs(d.RadiusM-40) > 1.5 {
		t.Fatalf("radius %.1f, want 40", d.RadiusM)
	}
	want := lateralG(50, 40)
	if math.Abs(d.LateralG-want) > 0.03 {
		t.Fatalf("lateral g %.3f, want %.3f", d.LateralG, want)
	}
	if d.Confidence < 0.6 || d.RoadClass != "primary" || d.WayID != 42 {
		t.Fatalf("unexpected detection %+v", d)
	}
}

func TestEvaluateGentleCurveIsBelowThreshold(t *testing.T) {
	shape := curveRoad(150)
	_, outcome := evaluateDrive(t, shape, []edgeSpec{{from: 0, to: len(shape) - 1, roadClass: "trunk"}}, 50)
	if outcome != OutcomeBelowThreshold {
		t.Fatalf("50 km/h on a 150 m bend is 0.13 g, got %s", outcome)
	}
}

func TestEvaluateJunctionUsesNominalRadius(t *testing.T) {
	east := straight(origin, 90, 200, 5)
	north := straight(east[len(east)-1], 0, 200, 5)
	shape := join(east, north)
	edges := []edgeSpec{
		{from: 0, to: 4, roadClass: "residential", intersecting: 2},
		{from: 4, to: 8, roadClass: "residential"},
	}
	d, outcome := evaluateDrive(t, shape, edges, 30)
	if outcome != OutcomeDetected || d.Method != MethodJunction || d.RadiusM != 12 {
		t.Fatalf("outcome %s method %s radius %v", outcome, d.Method, d.RadiusM)
	}
	if math.Abs(d.LateralG-lateralG(30, 12)) > 1e-9 {
		t.Fatalf("lateral g %.3f", d.LateralG)
	}
	corner := shape[4]
	if distanceM(point{Lat: d.Lat, Lon: d.Lon}, corner) > 1 {
		t.Fatal("a junction detection sits on the junction node")
	}

	edges[0].roadClass, edges[1].roadClass = "primary", "primary"
	d, _ = evaluateDrive(t, shape, edges, 30)
	if d.RadiusM != 20 {
		t.Fatalf("a junction between main roads uses the wider radius, got %v", d.RadiusM)
	}
}

func TestEvaluateRoundaboutFitsTheRing(t *testing.T) {
	center := offset(origin, 200, 20)
	south := offset(center, 0, -20)
	approach := straight(offset(south, -200, 0), 90, 200, 6)
	ring1 := arc(center, 20, 180, 90, 10)
	ring2 := arc(center, 20, 90, 0, 10)
	exit := straight(ring2[len(ring2)-1], 270, 200, 6)
	shape := join(approach, ring1, ring2, exit)
	a, r1, r2 := len(approach)-1, len(approach)-1+len(ring1)-1, len(approach)-1+len(ring1)-1+len(ring2)-1
	edges := []edgeSpec{
		{from: 0, to: a, roadClass: "secondary", intersecting: 1},
		{from: a, to: r1, roadClass: "secondary", roundabout: true, intersecting: 1},
		{from: r1, to: r2, roadClass: "secondary", roundabout: true, intersecting: 1},
		{from: r2, to: len(shape) - 1, roadClass: "secondary"},
	}
	d, outcome := evaluateDrive(t, shape, edges, 30)
	if outcome != OutcomeDetected || d.Method != MethodRoundabout {
		t.Fatalf("outcome %s method %s", outcome, d.Method)
	}
	if math.Abs(d.RadiusM-20) > 0.5 {
		t.Fatalf("ring radius %.2f, want 20", d.RadiusM)
	}
}

func TestEvaluateRefusesWhatTheMapCannotPlace(t *testing.T) {
	shape := curveRoad(40)
	reqs := feed(drive(shape, 50, 0), testTrigger)
	trace := traceFor(shape, []edgeSpec{{from: 0, to: len(shape) - 1}}, reqs[0].Fixes)
	trace.MatchedPoints[reqs[0].Trigger].Type = "unmatched"
	if _, outcome := Evaluate(*reqs[0], trace, testDetect, 15); outcome != OutcomeUnmatched {
		t.Fatalf("an unmatched fix in the turn should give nothing, got %s", outcome)
	}
	trace.MatchedPoints = trace.MatchedPoints[:2]
	if _, outcome := Evaluate(*reqs[0], trace, testDetect, 15); outcome != OutcomeUnmatched {
		t.Fatalf("a partial match should give nothing, got %s", outcome)
	}
}

func TestEvaluateIgnoresGPSHeadingNoiseOnAStraightRoad(t *testing.T) {
	line := straight(origin, 0, 600, 20)
	fixes := drive(line, 60, 0)
	fixes[4].Heading = 40
	fixes[5].Heading = 0
	reqs := feed(fixes, testTrigger)
	if len(reqs) != 1 {
		t.Fatalf("the jitter should still trigger once, got %d", len(reqs))
	}
	_, outcome := Evaluate(*reqs[0], traceFor(line, []edgeSpec{{from: 0, to: len(line) - 1}}, reqs[0].Fixes), testDetect, 15)
	if outcome != OutcomeNoRoadTurn {
		t.Fatalf("a straight road is not a turn, got %s", outcome)
	}
}

func TestJumpHashIsStableAndMovesFewKeys(t *testing.T) {
	moved := 0
	const keys = 10000
	counts := make([]int, 4)
	for i := range keys {
		k := vehicleKeyHash("t1", "vehicle-"+string(rune('a'+i%26))+time.Duration(i).String())
		a, b := jumpHash(k, 4), jumpHash(k, 5)
		counts[a]++
		if a != b {
			moved++
			if b != 4 {
				t.Fatalf("growing to 5 partitions may only move keys into the new one, moved %d→%d", a, b)
			}
		}
	}
	if moved < keys/7 || moved > keys/3 {
		t.Fatalf("about a fifth of keys should move, moved %d", moved)
	}
	for p, n := range counts {
		if n < keys/4-keys/20 || n > keys/4+keys/20 {
			t.Fatalf("partition %d holds %d of %d keys", p, n, keys)
		}
	}
}
