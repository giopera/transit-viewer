// Package geo has the few distance computations the checks need, on small areas.
package geo

import "math"

// Point is a longitude and a latitude, in degrees.
type Point struct{ Lon, Lat float64 }

const mPerDeg = 111195.0

// Dist is the distance in metres (equirectangular: exact enough below 100 km).
func Dist(a, b Point) float64 {
	k := math.Cos((a.Lat + b.Lat) / 2 * math.Pi / 180)
	return mPerDeg * math.Hypot((a.Lon-b.Lon)*k, a.Lat-b.Lat)
}

// ToSegment is the distance in metres from p to the segment a-b, and how far
// along it (0 to 1) the nearest point is.
func ToSegment(p, a, b Point) (dist, t float64) {
	k := math.Cos(p.Lat * math.Pi / 180)
	bx, by := (b.Lon-a.Lon)*k, b.Lat-a.Lat
	px, py := (p.Lon-a.Lon)*k, p.Lat-a.Lat
	if l := bx*bx + by*by; l > 0 {
		t = min(1, max(0, (px*bx+py*by)/l))
	}
	return mPerDeg * math.Hypot(px-t*bx, py-t*by), t
}

// ToLine is the distance in metres from p to a line; infinite without points.
func ToLine(p Point, line []Point) float64 {
	if len(line) == 0 {
		return math.Inf(1)
	}
	best := Dist(p, line[0])
	for i := 1; i < len(line); i++ {
		// Skip segments that cannot be nearer, cheaply.
		if d, _ := ToSegment(p, line[i-1], line[i]); d < best {
			best = d
		}
	}
	return best
}

// Length of a line in metres.
func Length(line []Point) float64 {
	var l float64
	for i := 1; i < len(line); i++ {
		l += Dist(line[i-1], line[i])
	}
	return l
}

// Simplify drops the points that are less than tol metres off the line (Douglas-Peucker).
func Simplify(line []Point, tol float64) []Point {
	if len(line) < 3 {
		return line
	}
	keep := make([]bool, len(line))
	keep[0], keep[len(line)-1] = true, true
	stack := [][2]int{{0, len(line) - 1}}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		worst, at := tol, -1
		for i := s[0] + 1; i < s[1]; i++ {
			if d, _ := ToSegment(line[i], line[s[0]], line[s[1]]); d > worst {
				worst, at = d, i
			}
		}
		if at >= 0 {
			keep[at] = true
			stack = append(stack, [2]int{s[0], at}, [2]int{at, s[1]})
		}
	}
	var out []Point
	for i, k := range keep {
		if k {
			out = append(out, line[i])
		}
	}
	return out
}

// Cell is a square of a grid of about 500 m, to find nearby things quickly.
type Cell struct{ X, Y int32 }

const cellDeg = 0.005

// CellOf returns the cell of a point.
func CellOf(p Point) Cell {
	return Cell{int32(math.Floor(p.Lon / cellDeg)), int32(math.Floor(p.Lat / cellDeg))}
}

// Around calls f for the cell of p and the eight next to it: everything within
// about 390 m of p at Italian latitudes is in one of them.
func Around(p Point, f func(Cell)) {
	c := CellOf(p)
	for dx := int32(-1); dx <= 1; dx++ {
		for dy := int32(-1); dy <= 1; dy++ {
			f(Cell{c.X + dx, c.Y + dy})
		}
	}
}

// Round keeps five decimals (about a metre).
func Round(deg float64) float64 { return math.Round(deg*1e5) / 1e5 }
