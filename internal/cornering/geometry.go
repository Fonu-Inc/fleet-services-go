package cornering

import "math"

const (
	earthRadiusM = 6371008.8
	gravity      = 9.80665
)

type point struct {
	Lat float64
	Lon float64
}

func radians(deg float64) float64 { return deg * math.Pi / 180 }
func degrees(rad float64) float64 { return rad * 180 / math.Pi }

func distanceM(a, b point) float64 {
	dLat := radians(b.Lat - a.Lat)
	dLon := radians(b.Lon - a.Lon)
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(radians(a.Lat))*math.Cos(radians(b.Lat))*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusM * math.Asin(math.Min(1, math.Sqrt(h)))
}

// bearingDeg is the initial compass bearing from a to b, 0–360.
func bearingDeg(a, b point) float64 {
	lat1, lat2 := radians(a.Lat), radians(b.Lat)
	dLon := radians(b.Lon - a.Lon)
	y := math.Sin(dLon) * math.Cos(lat2)
	x := math.Cos(lat1)*math.Sin(lat2) - math.Sin(lat1)*math.Cos(lat2)*math.Cos(dLon)
	return math.Mod(degrees(math.Atan2(y, x))+360, 360)
}

// signedTurnDeg is the turn from heading a to heading b in (-180, 180]; positive is clockwise.
func signedTurnDeg(a, b float64) float64 {
	d := math.Mod(b-a+540, 360) - 180
	if d == -180 {
		return 180
	}
	return d
}

func absTurnDeg(a, b float64) float64 { return math.Abs(signedTurnDeg(a, b)) }

// localXY projects onto a plane in metres around origin; fine over the few hundred metres of a turn.
func localXY(origin, p point) (float64, float64) {
	x := radians(p.Lon-origin.Lon) * math.Cos(radians(origin.Lat)) * earthRadiusM
	y := radians(p.Lat-origin.Lat) * earthRadiusM
	return x, y
}

// fitCircle is the algebraic (Kåsa) least-squares circle through the points; ok is false when they are collinear.
func fitCircle(points []point) (center point, radiusM float64, ok bool) {
	if len(points) < 3 {
		return point{}, 0, false
	}
	origin := points[0]
	var sx, sy, sxx, syy, sxy, sxz, syz, sz float64
	n := float64(len(points))
	for _, p := range points {
		x, y := localXY(origin, p)
		z := x*x + y*y
		sx += x
		sy += y
		sxx += x * x
		syy += y * y
		sxy += x * y
		sxz += x * z
		syz += y * z
		sz += z
	}
	// Solve [sxx sxy sx; sxy syy sy; sx sy n] [a b c]' = [-sxz -syz -sz]'
	m := [3][4]float64{
		{sxx, sxy, sx, -sxz},
		{sxy, syy, sy, -syz},
		{sx, sy, n, -sz},
	}
	sol, solved := solve3(m)
	if !solved {
		return point{}, 0, false
	}
	cx, cy := -sol[0]/2, -sol[1]/2
	r2 := cx*cx + cy*cy - sol[2]
	if r2 <= 0 {
		return point{}, 0, false
	}
	center = point{
		Lat: origin.Lat + degrees(cy/earthRadiusM),
		Lon: origin.Lon + degrees(cx/(earthRadiusM*math.Cos(radians(origin.Lat)))),
	}
	return center, math.Sqrt(r2), true
}

func solve3(m [3][4]float64) ([3]float64, bool) {
	for col := 0; col < 3; col++ {
		pivot := col
		for row := col + 1; row < 3; row++ {
			if math.Abs(m[row][col]) > math.Abs(m[pivot][col]) {
				pivot = row
			}
		}
		if math.Abs(m[pivot][col]) < 1e-9 {
			return [3]float64{}, false
		}
		m[col], m[pivot] = m[pivot], m[col]
		for row := 0; row < 3; row++ {
			if row == col {
				continue
			}
			f := m[row][col] / m[col][col]
			for k := col; k < 4; k++ {
				m[row][k] -= f * m[col][k]
			}
		}
	}
	return [3]float64{m[0][3] / m[0][0], m[1][3] / m[1][1], m[2][3] / m[2][2]}, true
}

// lateralG is v²/r in g for a speed in km/h and a radius in metres.
func lateralG(speedKPH, radiusM float64) float64 {
	if radiusM <= 0 {
		return 0
	}
	v := speedKPH / 3.6
	return v * v / radiusM / gravity
}

// path is a polyline with cumulative distance; near-duplicate vertices are merged so every segment has a heading.
type path struct {
	pts  []point
	cum  []float64
	head []float64
	// turnSum[v] is the signed turn summed over vertices 1..v.
	turnSum []float64
	// orig maps each kept vertex back to its index in the input.
	orig []int
}

const minSegmentM = 0.5

func newPath(input []point) path {
	p := path{}
	for i, pt := range input {
		if n := len(p.pts); n > 0 {
			d := distanceM(p.pts[n-1], pt)
			if d < minSegmentM {
				continue
			}
			p.cum = append(p.cum, p.cum[n-1]+d)
		} else {
			p.cum = append(p.cum, 0)
		}
		p.pts = append(p.pts, pt)
		p.orig = append(p.orig, i)
	}
	for i := 0; i+1 < len(p.pts); i++ {
		p.head = append(p.head, bearingDeg(p.pts[i], p.pts[i+1]))
	}
	p.turnSum = make([]float64, len(p.pts))
	for v := 1; v+1 < len(p.pts); v++ {
		p.turnSum[v] = p.turnSum[v-1] + signedTurnDeg(p.head[v-1], p.head[v])
	}
	if n := len(p.pts); n >= 2 {
		p.turnSum[n-1] = p.turnSum[n-2]
	}
	return p
}

func (p path) length() float64 {
	if len(p.cum) == 0 {
		return 0
	}
	return p.cum[len(p.cum)-1]
}

// vertexAt is the kept vertex for an input index, or the next one after it.
func (p path) vertexAt(inputIndex int) int {
	for v, o := range p.orig {
		if o >= inputIndex {
			return v
		}
	}
	return len(p.orig) - 1
}

// segmentAt is the segment containing distance d.
func (p path) segmentAt(d float64) int {
	for i := 1; i < len(p.cum); i++ {
		if p.cum[i] >= d {
			return i - 1
		}
	}
	return max(0, len(p.cum)-2)
}

func (p path) at(d float64) point {
	if len(p.pts) == 0 {
		return point{}
	}
	if len(p.pts) == 1 || d <= 0 {
		return p.pts[0]
	}
	i := p.segmentAt(d)
	seg := p.cum[i+1] - p.cum[i]
	f := math.Max(0, math.Min(1, (d-p.cum[i])/seg))
	return point{
		Lat: p.pts[i].Lat + f*(p.pts[i+1].Lat-p.pts[i].Lat),
		Lon: p.pts[i].Lon + f*(p.pts[i+1].Lon-p.pts[i].Lon),
	}
}

// turnBetween is the signed heading change from segment a to segment b.
func (p path) turnBetween(a, b int) float64 {
	if b <= a {
		return 0
	}
	return p.turnSum[b] - p.turnSum[a]
}

// headingChange is the net signed turn of the path between two distances along it.
func (p path) headingChange(from, to float64) (float64, bool) {
	if len(p.head) == 0 {
		return 0, false
	}
	return p.turnBetween(p.segmentAt(from), p.segmentAt(to)), true
}

// tightestArc is the smallest radius over any run of segments whose midpoints are at least minArcM apart,
// measured as arc length over heading change between the first and last segment. Measuring midpoint to
// midpoint makes a polyline sampled from a circle give that circle's radius exactly.
func (p path) tightestArc(from, to, minArcM float64) (radiusM float64, apex point, segments int, ok bool) {
	if len(p.head) < 2 {
		return 0, point{}, 0, false
	}
	first := max(0, p.segmentAt(from)-1)
	last := min(len(p.head)-1, p.segmentAt(to)+1)
	mid := func(s int) float64 { return (p.cum[s] + p.cum[s+1]) / 2 }
	best := math.Inf(1)
	bestA, bestB := 0, 0
	for a := first; a <= last; a++ {
		for b := a + 1; b <= last; b++ {
			arc := mid(b) - mid(a)
			if arc < minArcM {
				continue
			}
			turn := math.Abs(p.turnBetween(a, b))
			if turn < 1 {
				continue
			}
			if r := arc / radians(turn); r < best {
				best, bestA, bestB = r, a, b
				apex = p.at((mid(a) + mid(b)) / 2)
				segments = b - a + 1
			}
			break
		}
	}
	if math.IsInf(best, 1) {
		return 0, point{}, 0, false
	}
	// Shapes come rounded to 1e-6 degrees (about 0.1 m), enough to tilt short segments by a few degrees;
	// a circle fit over a well-sampled stretch averages that out.
	if bestB+2-bestA >= 5 {
		if _, r, ok := fitCircle(p.pts[bestA : bestB+2]); ok && r > best/2 && r < best*2 {
			best = r
		}
	}
	return best, apex, segments, true
}
