package drawer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/golang/geo/r3"
	"go.viam.com/rdk/referenceframe"
	"go.viam.com/rdk/spatialmath"
)

const (
	defaultTouchForce        = 1.5
	defaultTouchStartAboveMM = 1.0
	defaultTouchStepMM       = 0.2
	defaultTouchFineStepMM   = 0.05
	// firstTouchForce is where stepping turns fine: past it, one coarse step
	// into a stiff surface, a sticker on its backing say, can jump past max_force.
	firstTouchForce        = 0.3
	defaultTouchMaxDepthMM = 1.5
	// defaultPressMM is how far below the touched plane the pen draws. A card is
	// not flat: a probe map on armfarm07 put it 0.13 mm off its best plane on
	// average and 0.2 mm at worst, and drawn on the plane itself, a rigid pen
	// floated wherever the card dipped.
	defaultPressMM = 0.2
	// touchSettle lets the arm stop ringing before a step's force is read: a
	// reading taken while it still moves is the arm, not the paper.
	touchSettle   = 100 * time.Millisecond
	touchReadings = 3
	// stillBaselineN is how closely consecutive baselines must agree, well
	// under touch_off.force.
	stillBaselineN         = 0.1
	maxBaselineTries       = 10
	minTouchSpreadMM       = 20.0
	defaultMaxTiltPer100MM = 1.0
	// minTouchSpacingMM keeps added touches apart: closer, they only add time.
	minTouchSpacingMM  = 8.0
	defaultTouchPoints = 3
	maxTouchPoints     = 12
	// maxTouchStartAboveMM is as high as a touch that met the paper on its
	// first step starts again from.
	maxTouchStartAboveMM = 5.0
)

// TouchOffConfig finds the paper before each drawing by touching the pen down
// on it at three points with the arm still, where the force sensor is precise,
// and draws on the plane through them. A rigid pen has a few tenths of a
// millimetre between not touching and pressing hard, less than a sheet's tilt
// across its width. It needs force_guard, whose sensor it reads.
type TouchOffConfig struct {
	// Force is what counts as touching, over a still reading 1 mm up. The plane
	// passes through where each touch reached it, so it is also roughly what
	// the pen draws with.
	Force float64 `json:"force,omitempty"`
	// StartAboveMM is how far above the paper's configured height each touch
	// starts stepping down.
	StartAboveMM float64 `json:"start_above_mm,omitempty"`
	// StepMM is the step down until the pen first feels the paper, FineStepMM
	// the step after.
	StepMM     float64 `json:"step_mm,omitempty"`
	FineStepMM float64 `json:"fine_step_mm,omitempty"`
	// MaxDepthMM is how far below the configured height a touch may go before
	// it gives up: no paper there.
	MaxDepthMM float64 `json:"max_depth_mm,omitempty"`
	// MaxTiltPer100MM is the steepest plane the touches may fit before the
	// drawing is refused as a sheet lying on something. Default 1. A surface
	// that slopes by design, such as the top card of a spring-loaded stack held
	// down at one end by a feed roller, needs more.
	MaxTiltPer100MM float64 `json:"max_tilt_mm_per_100mm,omitempty"`
	// Points is how many touches: 3 fix a plane; more follow a surface that
	// rises and falls between them, such as a tag lying over strips of tape,
	// at about 3 s each. Default 3; a draw may carry its own.
	Points int `json:"points,omitempty"`
	// PressMM is how far below the touched plane the pen draws, so it stays on
	// the paper where the sheet dips. Each 0.1 mm presses about 1 N more with a
	// felt tip on card.
	PressMM *float64 `json:"press_mm,omitempty"`
	// ReuseForceTolerance is how far a draw's mean stroke force may be from
	// that of the draws that touched off first, when it went on their plane
	// (see touch_every), before the next draw touches off again. Default 1.
	ReuseForceTolerance float64 `json:"reuse_force_tolerance,omitempty"`
}

func (c TouchOffConfig) pressMM() float64 {
	if c.PressMM == nil {
		return defaultPressMM
	}
	return *c.PressMM
}

func (c *TouchOffConfig) withDefaults() TouchOffConfig {
	out := *c
	def := func(v *float64, d float64) {
		if *v == 0 {
			*v = d
		}
	}
	def(&out.Force, defaultTouchForce)
	def(&out.StartAboveMM, defaultTouchStartAboveMM)
	def(&out.StepMM, defaultTouchStepMM)
	def(&out.FineStepMM, defaultTouchFineStepMM)
	def(&out.MaxDepthMM, defaultTouchMaxDepthMM)
	def(&out.MaxTiltPer100MM, defaultMaxTiltPer100MM)
	def(&out.ReuseForceTolerance, defaultReuseForceTolerance)
	if out.Points == 0 {
		out.Points = defaultTouchPoints
	}
	return out
}

func (c *TouchOffConfig) validate(guard *ForceGuardConfig) error {
	if guard == nil {
		return errors.New("touch_off needs force_guard, whose sensor it reads")
	}
	for name, v := range map[string]float64{
		"force": c.Force, "start_above_mm": c.StartAboveMM, "step_mm": c.StepMM, "fine_step_mm": c.FineStepMM,
		"max_depth_mm": c.MaxDepthMM, "press_mm": c.pressMM(), "max_tilt_mm_per_100mm": c.MaxTiltPer100MM,
		"reuse_force_tolerance": c.ReuseForceTolerance,
	} {
		if v < 0 {
			return fmt.Errorf("touch_off.%s must be >= 0 (0 uses the default), got %g", name, v)
		}
	}
	if c.Points != 0 && (c.Points < 3 || c.Points > maxTouchPoints) {
		return fmt.Errorf("touch_off.points must be 3 to %d (0 uses %d), got %d", maxTouchPoints, defaultTouchPoints, c.Points)
	}
	if force := c.withDefaults().Force; force >= guard.MaxForce {
		return fmt.Errorf("touch_off.force (%g) must be below force_guard.max_force (%g)", force, guard.MaxForce)
	}
	return nil
}

// touchPlane is z = z0 + bx*(x-x0) + by*(y-y0) in world mm, plus, with more
// than three touches, each touch's height off that plane spread between them:
// a tag lying over strips of tape rises and falls by the tape's thickness, which
// no one plane follows.
type touchPlane struct {
	x0, y0, z0, bx, by float64
	bumps              []r3.Vector
}

func (p *touchPlane) z(x, y float64) float64 {
	return p.flat(x, y) + p.bump(x, y)
}

func (p *touchPlane) flat(x, y float64) float64 {
	return p.z0 + p.bx*(x-p.x0) + p.by*(y-p.y0)
}

// bump weighs each touch's height off the plane by inverse square distance, so
// it is exact at a touch and blends between them.
func (p *touchPlane) bump(x, y float64) float64 {
	var sum, weights float64
	for _, b := range p.bumps {
		d2 := (x-b.X)*(x-b.X) + (y-b.Y)*(y-b.Y)
		if d2 < 1e-6 {
			return b.Z
		}
		sum += b.Z / d2
		weights += 1 / d2
	}
	if weights == 0 {
		return 0
	}
	return sum / weights
}

// maxBump is the largest height off the plane at a touch.
func (p *touchPlane) maxBump() float64 {
	m := 0.0
	for _, b := range p.bumps {
		m = math.Max(m, math.Abs(b.Z))
	}
	return m
}

// fitPlane is the least-squares plane through the touches, with what each sits
// off it kept as a bump. Three touches fix a plane exactly and leave none.
func fitPlane(pts []r3.Vector) (*touchPlane, error) {
	if len(pts) == 3 {
		return planeThrough([3]r3.Vector{pts[0], pts[1], pts[2]})
	}
	if len(pts) < 3 {
		return nil, errors.New("touch-off needs at least three points")
	}
	var cx, cy, cz float64
	for _, p := range pts {
		cx, cy, cz = cx+p.X, cy+p.Y, cz+p.Z
	}
	n := float64(len(pts))
	cx, cy, cz = cx/n, cy/n, cz/n
	var sxx, sxy, syy, sxz, syz float64
	for _, p := range pts {
		dx, dy, dz := p.X-cx, p.Y-cy, p.Z-cz
		sxx, sxy, syy, sxz, syz = sxx+dx*dx, sxy+dx*dy, syy+dy*dy, sxz+dx*dz, syz+dy*dz
	}
	det := sxx*syy - sxy*sxy
	if math.Abs(det) < 1e-6*(sxx+syy)*(sxx+syy) {
		return nil, errors.New("touch-off points lie in a line, so they fix no plane")
	}
	plane := &touchPlane{x0: cx, y0: cy, z0: cz, bx: (sxz*syy - syz*sxy) / det, by: (syz*sxx - sxz*sxy) / det}
	for _, p := range pts {
		plane.bumps = append(plane.bumps, r3.Vector{X: p.X, Y: p.Y, Z: p.Z - plane.flat(p.X, p.Y)})
	}
	return plane, nil
}

// tilt is the plane's steepest slope, in mm per mm.
func (p *touchPlane) tilt() float64 {
	return math.Hypot(p.bx, p.by)
}

func planeThrough(pts [3]r3.Vector) (*touchPlane, error) {
	u, v := pts[1].Sub(pts[0]), pts[2].Sub(pts[0])
	n := u.Cross(v)
	if math.Abs(n.Z) < 1e-6*u.Norm()*v.Norm() {
		return nil, errors.New("touch-off points lie in a line, so they fix no plane")
	}
	return &touchPlane{x0: pts[0].X, y0: pts[0].Y, z0: pts[0].Z, bx: -n.X / n.Z, by: -n.Y / n.Z}, nil
}

type touchSample struct{ z, force float64 }

// contactZ is where the force first reached force, interpolated between the two
// steps either side of it: snapping to a step would put each touch up to a step
// off, by a different amount at each point, and the plane would read that as tilt.
func contactZ(samples []touchSample, force float64) (float64, bool) {
	for i := 1; i < len(samples); i++ {
		prev, cur := samples[i-1], samples[i]
		if cur.force < force {
			continue
		}
		if cur.force == prev.force {
			return cur.z, true
		}
		f := (force - prev.force) / (cur.force - prev.force)
		return prev.z + f*(cur.z-prev.z), true
	}
	return 0, false
}

// touchPointsFor is where to touch: three of the drawing's own points spanning
// the largest triangle, so each touch lands where the pen will draw, on the
// sheet and not the mat around it, and its dot is drawn over. A drawing too
// narrow to span one falls back to a box around it.
func touchPointsFor(polylines []Polyline, first int) [3][2]float64 {
	var pts [][2]float64
	for _, poly := range polylines[first:] {
		pts = append(pts, poly...)
	}
	hull := convexHull(pts)
	var best [3][2]float64
	bestArea := 0.0
	for i := 0; i < len(hull); i++ {
		for j := i + 1; j < len(hull); j++ {
			for k := j + 1; k < len(hull); k++ {
				if a := triangleArea(hull[i], hull[j], hull[k]); a > bestArea {
					best, bestArea = [3][2]float64{hull[i], hull[j], hull[k]}, a
				}
			}
		}
	}
	if bestArea >= minTouchSpreadMM*minTouchSpreadMM/2 {
		return best
	}
	return boxTouchPoints(pts)
}

func triangleArea(a, b, c [2]float64) float64 {
	return math.Abs((b[0]-a[0])*(c[1]-a[1])-(b[1]-a[1])*(c[0]-a[0])) / 2
}

// convexHull is the hull's corners, by Andrew's monotone chain.
func convexHull(pts [][2]float64) [][2]float64 {
	p := append([][2]float64(nil), pts...)
	sort.Slice(p, func(i, j int) bool { return p[i][0] < p[j][0] || (p[i][0] == p[j][0] && p[i][1] < p[j][1]) })
	if len(p) < 3 {
		return p
	}
	cross := func(o, a, b [2]float64) float64 { return (a[0]-o[0])*(b[1]-o[1]) - (a[1]-o[1])*(b[0]-o[0]) }
	hull := make([][2]float64, 0, 2*len(p))
	for _, pass := range [2]bool{false, true} {
		start := len(hull)
		for n := range p {
			q := p[n]
			if pass {
				q = p[len(p)-1-n]
			}
			for len(hull) >= start+2 && cross(hull[len(hull)-2], hull[len(hull)-1], q) <= 0 {
				hull = hull[:len(hull)-1]
			}
			hull = append(hull, q)
		}
		hull = hull[:len(hull)-1]
	}
	return hull
}

// boxTouchPoints is two corners and the far edge's middle of a box around pts,
// at least minTouchSpreadMM each way.
func boxTouchPoints(pts [][2]float64) [3][2]float64 {
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range pts {
		minX, maxX = math.Min(minX, p[0]), math.Max(maxX, p[0])
		minY, maxY = math.Min(minY, p[1]), math.Max(maxY, p[1])
	}
	grow := func(lo, hi float64) (float64, float64) {
		if hi-lo >= minTouchSpreadMM {
			return lo, hi
		}
		mid := (lo + hi) / 2
		return mid - minTouchSpreadMM/2, mid + minTouchSpreadMM/2
	}
	minX, maxX = grow(minX, maxX)
	minY, maxY = grow(minY, maxY)
	return [3][2]float64{{minX, minY}, {maxX, minY}, {(minX + maxX) / 2, maxY}}
}

// touchPointsN is touchPointsFor's three, then as many more of the drawing's
// points, each the one farthest from those already chosen, so the touches
// spread over everything about to be drawn.
func touchPointsN(polylines []Polyline, first, n int) [][2]float64 {
	base := touchPointsFor(polylines, first)
	out := [][2]float64{base[0], base[1], base[2]}
	var pts [][2]float64
	for _, poly := range polylines[first:] {
		pts = append(pts, poly...)
	}
	for len(out) < n {
		best, bestD := -1, minTouchSpacingMM
		for i, p := range pts {
			d := math.Inf(1)
			for _, q := range out {
				d = math.Min(d, math.Hypot(p[0]-q[0], p[1]-q[1]))
			}
			if d > bestD {
				best, bestD = i, d
			}
		}
		if best < 0 {
			break
		}
		out = append(out, pts[best])
	}
	return out
}

// touchOff touches the pen down at each point in turn and fits the paper's plane.
func (d *drawer) touchOff(
	ctx context.Context, fs *referenceframe.FrameSystem, run *forceRun, at []r3.Vector,
	orientation spatialmath.Orientation, zDown float64,
) (*touchPlane, []r3.Vector, error) {
	cfg := d.cfg.TouchOff.withDefaults()
	found := make([]r3.Vector, len(at))
	for i, p := range at {
		z, err := d.touchOne(ctx, fs, run, p, orientation, zDown, cfg)
		if err != nil {
			return nil, nil, fmt.Errorf("touch-off %d of %d at (%.1f, %.1f): %w", i+1, len(at), p.X, p.Y, err)
		}
		found[i] = r3.Vector{X: p.X, Y: p.Y, Z: z}
	}
	plane, err := fitPlane(found)
	if err != nil {
		return nil, nil, err
	}
	if 100*plane.tilt() > cfg.MaxTiltPer100MM {
		return nil, nil, fmt.Errorf("the touches fit a plane sloping %.2f mm per 100 mm, more than touch_off.max_tilt_mm_per_100mm (%g); "+
			"check the paper is flat and nothing was under the pen", 100*plane.tilt(), cfg.MaxTiltPer100MM)
	}
	zs := make([]string, len(found))
	for i, f := range found {
		zs[i] = fmt.Sprintf("%.2f", f.Z)
	}
	d.logger.Infof("drawer: touched off at z %s; paper slopes %.2f mm per 100 mm, bumps up to %.2f mm",
		strings.Join(zs, ", "), 100*plane.tilt(), plane.maxBump())
	return plane, found, nil
}

// Every move down is guarded like a drawing's: a capped pen, being longer, meets
// the paper on the way down to the start of a touch, and trips the lower limit
// there. The lift is not: moving away can only ease the force, and a guard that
// stopped it would leave the pen pressing.
func (d *drawer) touchOne(
	ctx context.Context, fs *referenceframe.FrameSystem, run *forceRun, p r3.Vector, orientation spatialmath.Orientation,
	zDown float64, cfg TouchOffConfig,
) (float64, error) {
	move := func(z float64, linear, clear bool) error {
		target := spatialmath.NewPose(r3.Vector{X: p.X, Y: p.Y, Z: z}, orientation)
		return d.guardedMove(ctx, fs, []spatialmath.Pose{target}, run, linear, clear, nil)
	}
	// A free move that also descends can dip below its end on the way, so the
	// arm crosses between touches high and only comes down straight.
	travel := zDown + baselineHeightMM
	lift := func() {
		up := spatialmath.NewPose(r3.Vector{X: p.X, Y: p.Y, Z: travel}, orientation)
		if err := d.planAndExecute(ctx, fs, up, d.constraints(true)); err != nil {
			d.logger.Warnf("drawer: lift after touch-off: %v", err)
		}
	}
	if err := move(travel, false, true); err != nil {
		return 0, err
	}
	start := zDown + cfg.StartAboveMM
descend:
	for {
		if err := move(start, true, true); err != nil {
			return 0, err
		}
		baseline, err := d.stillBaseline(ctx)
		if err != nil {
			return 0, err
		}
		samples := []touchSample{{z: start}}
		step := cfg.StepMM
		for z := start - step; z >= zDown-cfg.MaxDepthMM-1e-9; z -= step {
			if err := move(z, true, false); err != nil {
				lift()
				return 0, err
			}
			force, err := d.settledForce(ctx, baseline)
			if err != nil {
				lift()
				return 0, err
			}
			samples = append(samples, touchSample{z: z, force: force})
			if force > d.forceGuard.max {
				lift()
				return 0, &excessForceError{force: force, limit: d.forceGuard.max}
			}
			if cz, ok := contactZ(samples, cfg.Force); ok {
				lift()
				// Contact on the first step means the paper is at or above the start: the
				// baseline was taken pressing on it, and no reading can come out higher.
				if len(samples) == 2 && start+cfg.StartAboveMM <= zDown+maxTouchStartAboveMM {
					start += cfg.StartAboveMM
					d.logger.Infof("drawer: touch at (%.1f, %.1f) met the paper on its first step; starting again from z %.2f",
						p.X, p.Y, start)
					continue descend
				}
				d.logger.Infof("drawer: touch at (%.1f, %.1f): %.1f N at z %.2f, contact at %.2f",
					p.X, p.Y, force, z, cz)
				return cz, nil
			}
			if force >= firstTouchForce {
				step = cfg.FineStepMM
			}
		}
		lift()
		return 0, fmt.Errorf("felt nothing down to %.1f mm below the paper's configured height; is there paper there?", cfg.MaxDepthMM)
	}
}

// stillBaseline measures until two baselines in a row agree. After the long
// straight drop to a touch the reading keeps drifting for a while, and a
// baseline taken during it read paper 0.8 mm before the pen reached it.
func (d *drawer) stillBaseline(ctx context.Context) (float64, error) {
	prev, err := d.forceGuard.measureBaseline(ctx)
	if err != nil {
		return 0, err
	}
	for i := 0; i < maxBaselineTries; i++ {
		cur, err := d.forceGuard.measureBaseline(ctx)
		if err != nil {
			return 0, err
		}
		if math.Abs(cur-prev) <= stillBaselineN {
			return cur, nil
		}
		prev = cur
	}
	return 0, fmt.Errorf("the force reading kept drifting by more than %g N with the arm still", stillBaselineN)
}

// settledForce waits for the arm to stop ringing, then averages a few readings
// and returns how far they are from baseline.
func (d *drawer) settledForce(ctx context.Context, baseline float64) (float64, error) {
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(touchSettle):
	}
	var sum float64
	for range touchReadings {
		v, err := d.forceGuard.read(ctx)
		if err != nil {
			return 0, fmt.Errorf("force_guard: read %q: %w", d.forceGuard.reading, err)
		}
		sum += v
	}
	return math.Abs(sum/touchReadings - baseline), nil
}

// onPlane moves every waypoint from the configured paper height onto the
// touched plane, keeping its height above the paper, and presses the pen-down
// ones press below it.
func onPlane(wps []waypoint, plane *touchPlane, zDown, press float64) {
	for i := range wps {
		wps[i].z += plane.z(wps[i].x, wps[i].y) - zDown
		if wps[i].contact {
			wps[i].z -= press
		}
	}
}

// touchedPaper is a sheet's plane and where the sheet was.
type touchedPaper struct {
	corner, across r3.Vector
	plane          *touchPlane
}

func (t *touchedPaper) same(paper surface) bool {
	return t != nil && t.corner.Distance(paper.corner.Point()) < 0.5 && t.across.Distance(paper.across) < 1e-3
}

// paperPlane touches the paper off, or reuses what was measured: the sheet's
// own plane for a drawing resuming on it, the mat's for a draw that touches off
// only every so often.
func (d *drawer) paperPlane(
	ctx context.Context, fs *referenceframe.FrameSystem, run *forceRun, polylines []Polyline, startAt int,
	paper surface, zDown float64,
) (*touchPlane, matUse, error) {
	if startAt > 0 && d.touched.same(paper) {
		return d.touched.plane, matUnused, nil
	}
	corner := paper.corner.Point()
	n := d.cfg.TouchOff.withDefaults().Points
	if paper.touchPoints > 0 {
		n = paper.touchPoints
	}
	var at []r3.Vector
	for _, p := range touchPointsN(polylines, startAt, n) {
		x, y := paperToWorld(corner, paper.across, p)
		at = append(at, r3.Vector{X: x, Y: y})
	}
	if plane, ok := d.mat.reusable(zDown, at, paper.touchEvery); ok {
		d.mat.reused++
		d.logger.Infof("drawer: no touch-off; drawing on the plane of the last %d, sloping %.2f mm per 100 mm (draw %d of %d)",
			len(d.mat.touchOffs), 100*plane.tilt(), d.mat.reused+1, paper.touchEvery)
		d.touched = &touchedPaper{corner: corner, across: paper.across, plane: plane}
		return plane, matReused, nil
	}
	plane, found, err := d.touchOff(ctx, fs, run, at, paper.corner.Orientation(), zDown)
	if err != nil {
		return nil, matUnused, err
	}
	d.touched = &touchedPaper{corner: corner, across: paper.across, plane: plane}
	if paper.touchEvery < 2 {
		return plane, matUnused, nil
	}
	d.mat = d.mat.add(zDown, found)
	return plane, matTouched, nil
}

func (d *drawer) settleMat(use matUse, run *forceRun, finished bool) {
	if use == matUnused {
		return
	}
	tolerance := d.cfg.TouchOff.withDefaults().ReuseForceTolerance
	if why := d.mat.settle(use, run.strokes, finished, tolerance); why != "" {
		d.logger.Infof("drawer: the next draw touches off again: %s", why)
	}
}
