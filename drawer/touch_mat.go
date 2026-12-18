package drawer

import (
	"fmt"
	"math"
	"sort"

	"github.com/golang/geo/r3"
)

const (
	// maxMatTouchOffs is how many touch-offs a mat's plane is fitted through.
	maxMatTouchOffs = 6
	// matReachMM is how far outside the touches already made a drawing may lie
	// and still go on their plane. A plane fitted on one small tag and carried
	// to the next was 2.3 mm off at the 95th percentile on armfarm07.
	matReachMM = 30.0
	// matSameHeightMM is how far apart two sheets' configured heights may be
	// and still count as lying on the same mat.
	matSameHeightMM = 0.5
	// matShiftMM is how far a touch-off's middle touch may sit off the plane of
	// those before it before they are dropped as measured on a mat since moved.
	matShiftMM                 = 0.2
	defaultReuseForceTolerance = 1.0
)

type matUse int

const (
	matUnused matUse = iota
	matTouched
	matReused
)

// touchedMat is what the last few touch-offs measured of a flat surface that
// sheets lie anywhere on, so the draws between touch-offs go on one plane
// through all of them.
type touchedMat struct {
	zDown float64
	// touchOffs holds each touch-off's contacts, oldest first.
	touchOffs [][]r3.Vector
	// usual is the mean stroke force of each draw that touched off first: what
	// a pen at the right height reads.
	usual forceStats
	// reused counts the draws since the last touch-off.
	reused int
	stale  bool
}

func (m *touchedMat) contacts() []r3.Vector {
	var out []r3.Vector
	for _, t := range m.touchOffs {
		out = append(out, t...)
	}
	return out
}

func (m *touchedMat) plane() (*touchPlane, error) {
	plane, err := fitPlane(m.contacts())
	if err != nil {
		return nil, err
	}
	plane.bumps = nil
	return plane, nil
}

// reusable is the mat's plane when a draw at these points may go on it without
// touching off: touched off once in every draws, on the same mat, within reach
// of what was touched.
func (m *touchedMat) reusable(zDown float64, at []r3.Vector, every int) (*touchPlane, bool) {
	if m == nil || m.stale || m.reused >= every-1 || math.Abs(zDown-m.zDown) > matSameHeightMM {
		return nil, false
	}
	if !m.reaches(at) {
		return nil, false
	}
	plane, err := m.plane()
	return plane, err == nil
}

func (m *touchedMat) reaches(at []r3.Vector) bool {
	var touched [][2]float64
	for _, c := range m.contacts() {
		touched = append(touched, [2]float64{c.X, c.Y})
	}
	hull := convexHull(touched)
	for _, p := range at {
		if hullDistance(hull, [2]float64{p.X, p.Y}) > matReachMM {
			return false
		}
	}
	return true
}

// add is the mat with a new touch-off on it. Contacts that have moved off the
// plane of those before, or that are on another mat, start it over.
func (m *touchedMat) add(zDown float64, found []r3.Vector) *touchedMat {
	if m == nil || math.Abs(zDown-m.zDown) > matSameHeightMM || m.shifted(found) {
		return &touchedMat{zDown: zDown, touchOffs: [][]r3.Vector{found}}
	}
	m.touchOffs = append(m.touchOffs, found)
	if len(m.touchOffs) > maxMatTouchOffs {
		m.touchOffs = m.touchOffs[1:]
	}
	m.reused, m.stale = 0, false
	return m
}

// shifted judges by the middle touch, so one touch on a strip of tape does not
// throw the mat away, and only within reach, where the plane can be trusted.
func (m *touchedMat) shifted(found []r3.Vector) bool {
	plane, err := m.plane()
	if err != nil || !m.reaches(found) {
		return false
	}
	off := make([]float64, len(found))
	for i, f := range found {
		off[i] = f.Z - plane.z(f.X, f.Y)
	}
	sort.Float64s(off)
	return math.Abs(off[len(off)/2]) > matShiftMM
}

// settle takes in how a draw on the mat went, and returns why the next one
// must touch off again, if it must.
func (m *touchedMat) settle(use matUse, strokes forceStats, finished bool, tolerance float64) string {
	enough := finished && strokes.samples >= minPenForceSamples
	switch {
	case use == matTouched && enough:
		m.usual.record(strokes.mean())
	case use == matReused && !finished:
		m.stale = true
		return "the last draw on a reused plane did not finish"
	case use == matReused && enough && m.usual.samples > 0 && math.Abs(strokes.mean()-m.usual.mean()) > tolerance:
		m.stale = true
		return fmt.Sprintf("the last draw's strokes read %.2f N, more than %g N from the usual %.2f N",
			strokes.mean(), tolerance, m.usual.mean())
	}
	return ""
}

// hullDistance is how far p lies outside a convex hull given counter-clockwise,
// 0 inside it.
func hullDistance(hull [][2]float64, p [2]float64) float64 {
	inside, nearest := len(hull) >= 3, math.Inf(1)
	for i, a := range hull {
		b := hull[(i+1)%len(hull)]
		ex, ey := b[0]-a[0], b[1]-a[1]
		px, py := p[0]-a[0], p[1]-a[1]
		if ex*py-ey*px < 0 {
			inside = false
		}
		t := 0.0
		if l2 := ex*ex + ey*ey; l2 > 0 {
			t = math.Max(0, math.Min(1, (px*ex+py*ey)/l2))
		}
		nearest = math.Min(nearest, math.Hypot(px-t*ex, py-t*ey))
	}
	if inside {
		return 0
	}
	return nearest
}
