package drawer

import (
	"testing"

	"github.com/golang/geo/r3"
	"go.viam.com/test"
)

// matZ is a mat at 287 mm sloping 0.5 mm per 100 mm in x.
func matZ(x, _ float64) float64 { return 287 + 0.005*(x-200) }

func tagTouches(x, y, lift float64) []r3.Vector {
	var out []r3.Vector
	for _, o := range [][2]float64{{-30, -15}, {30, -15}, {0, 15}} {
		out = append(out, r3.Vector{X: x + o[0], Y: y + o[1], Z: matZ(x+o[0], y+o[1]) + lift})
	}
	return out
}

func tagAt(x, y float64) []r3.Vector {
	return []r3.Vector{{X: x - 30, Y: y - 15}, {X: x + 30, Y: y - 15}, {X: x, Y: y + 15}}
}

func TestTouchedMat_aDrawWithinReachGoesOnThePooledPlane(t *testing.T) {
	var mat *touchedMat
	_, ok := mat.reusable(287, tagAt(200, 50), 10)
	test.That(t, ok, test.ShouldBeFalse)

	mat = mat.add(287, tagTouches(200, 50, 0))
	mat = mat.add(287, tagTouches(350, 200, 0))
	plane, ok := mat.reusable(287, tagAt(280, 120), 10)
	test.That(t, ok, test.ShouldBeTrue)
	test.That(t, plane.z(280, 120), test.ShouldAlmostEqual, matZ(280, 120), 1e-6)
	test.That(t, plane.bumps, test.ShouldBeEmpty)

	_, ok = mat.reusable(287, tagAt(200, -100), 10) // 135 mm outside the touches
	test.That(t, ok, test.ShouldBeFalse)
	_, ok = mat.reusable(338, tagAt(280, 120), 10) // portrait paper's height
	test.That(t, ok, test.ShouldBeFalse)
}

func TestTouchedMat_touchesOffOnceInEvery(t *testing.T) {
	mat := (*touchedMat)(nil).add(287, tagTouches(200, 50, 0))
	for range 9 {
		_, ok := mat.reusable(287, tagAt(200, 50), 10)
		test.That(t, ok, test.ShouldBeTrue)
		mat.reused++
	}
	_, ok := mat.reusable(287, tagAt(200, 50), 10)
	test.That(t, ok, test.ShouldBeFalse)

	mat = mat.add(287, tagTouches(200, 50, 0))
	_, ok = mat.reusable(287, tagAt(200, 50), 10)
	test.That(t, ok, test.ShouldBeTrue)
	_, ok = mat.reusable(287, tagAt(200, 50), 1)
	test.That(t, ok, test.ShouldBeFalse)
}

func TestTouchedMat_keepsOnlyTheLastTouchOffs(t *testing.T) {
	var mat *touchedMat
	for i := range maxMatTouchOffs + 2 {
		mat = mat.add(287, tagTouches(200+float64(i), 50, 0))
	}
	test.That(t, len(mat.touchOffs), test.ShouldEqual, maxMatTouchOffs)
	test.That(t, mat.touchOffs[0][0].X, test.ShouldEqual, 172.0)
}

func TestTouchedMat_aMatThatMovedStartsOver(t *testing.T) {
	mat := (*touchedMat)(nil).add(287, tagTouches(200, 50, 0))
	mat = mat.add(287, tagTouches(350, 200, 0))
	mat.usual.record(2.2)

	moved := mat.add(287, tagTouches(280, 120, 0.5))
	test.That(t, len(moved.touchOffs), test.ShouldEqual, 1)
	test.That(t, moved.usual.samples, test.ShouldEqual, 0)
}

func TestTouchedMat_aFarTagOffOneTagsPlaneDoesNotStartItOver(t *testing.T) {
	first := tagTouches(200, 50, 0)
	first[2].Z += 0.1 // a 3-touch plane 0.33 mm per 100 mm out in y
	mat := (*touchedMat)(nil).add(287, first)
	test.That(t, len(mat.add(287, tagTouches(200, 250, 0)).touchOffs), test.ShouldEqual, 2)
}

func TestTouchedMat_oneTouchOnTapeDoesNotStartItOver(t *testing.T) {
	mat := (*touchedMat)(nil).add(287, tagTouches(200, 50, 0))
	mat = mat.add(287, tagTouches(350, 200, 0))
	taped := tagTouches(280, 120, 0)
	taped[1].Z += 1.0
	test.That(t, len(mat.add(287, taped).touchOffs), test.ShouldEqual, 3)
}

func TestTouchedMat_forceOffTheUsualTouchesOffNext(t *testing.T) {
	mat := (*touchedMat)(nil).add(287, tagTouches(200, 50, 0))
	test.That(t, mat.settle(matTouched, stats(2.2, 200), true, 1), test.ShouldEqual, "")
	test.That(t, mat.usual.mean(), test.ShouldAlmostEqual, 2.2)

	for _, tc := range []struct {
		name     string
		strokes  forceStats
		finished bool
		stale    bool
	}{
		{"as usual", stats(2.6, 200), true, false},
		{"pressing hard", stats(3.5, 200), true, true},
		{"pen floating", stats(1.0, 200), true, true},
		{"too few readings to judge", stats(5.0, minPenForceSamples-1), true, false},
		{"stopped part way", stats(2.2, 200), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mat.stale = false
			why := mat.settle(matReused, tc.strokes, tc.finished, 1)
			test.That(t, mat.stale, test.ShouldEqual, tc.stale)
			test.That(t, why != "", test.ShouldEqual, tc.stale)
			_, ok := mat.reusable(287, tagAt(200, 50), 10)
			test.That(t, ok, test.ShouldEqual, !tc.stale)
		})
	}
	test.That(t, mat.usual.samples, test.ShouldEqual, 1)

	mat.stale = true
	mat = mat.add(287, tagTouches(200, 50, 0))
	test.That(t, mat.stale, test.ShouldBeFalse)
}

func TestHullDistance(t *testing.T) {
	square := convexHull([][2]float64{{0, 0}, {100, 0}, {100, 100}, {0, 100}})
	test.That(t, hullDistance(square, [2]float64{50, 50}), test.ShouldEqual, 0.0)
	test.That(t, hullDistance(square, [2]float64{130, 50}), test.ShouldAlmostEqual, 30.0)
	test.That(t, hullDistance(square, [2]float64{103, 104}), test.ShouldAlmostEqual, 5.0)
	test.That(t, hullDistance(convexHull([][2]float64{{0, 0}, {100, 0}}), [2]float64{50, 20}), test.ShouldAlmostEqual, 20.0)
}

func TestForceRun_strokesAreInTheSummary(t *testing.T) {
	run := &forceRun{}
	run.strokes.add(stats(2, 10))
	run.strokes.add(stats(4, 10))
	strokes, ok := run.summary()["strokes"].(map[string]any)
	test.That(t, ok, test.ShouldBeTrue)
	test.That(t, strokes["mean"], test.ShouldEqual, 3.0)
	test.That(t, strokes["samples"], test.ShouldEqual, 20)
}
