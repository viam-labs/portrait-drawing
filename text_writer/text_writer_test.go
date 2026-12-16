package textwriter

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/golang/geo/r3"
	"go.viam.com/rdk/logging"
	"go.viam.com/rdk/services/generic"
	"go.viam.com/rdk/spatialmath"
	"go.viam.com/test"

	"github.com/viam-labs/portrait-drawing/drawer"
)

func card() *drawer.PoseConfig {
	return &drawer.PoseConfig{
		Translation: r3.Vector{X: 100, Y: 50, Z: 20},
		Orientation: &spatialmath.OrientationConfig{Type: spatialmath.OrientationVectorDegreesType, Value: map[string]any{"x": 0.0, "y": 0.0, "z": -1.0, "th": 0.0}},
	}
}

func cardConfig() *Config {
	return &Config{Drawer: "d", PaperTopLeftCorner: card(), PaperWidthMM: 85.9, PaperHeightMM: 59.2}
}

type fakeDrawer struct {
	cmds []map[string]any
	resp map[string]any
	err  error
}

func (f *fakeDrawer) DoCommand(_ context.Context, cmd map[string]any) (map[string]any, error) {
	f.cmds = append(f.cmds, cmd)
	return f.resp, f.err
}

const layoutJSON = `{"polylines": [[[1, 2], [3, 4]], [[5, 6], [7, 8]]], "font": "timesi (single-stroke)", "cap_mm": 7.2}`

func newTestWriter(t *testing.T, cfg *Config, drawer *fakeDrawer, out string, runErr error) (*textWriter, *[]string) {
	t.Helper()
	var got []string
	run := func(_ context.Context, args ...string) ([]byte, error) {
		got = args
		return []byte(out), runErr
	}
	return newWithClients(generic.Named("writer"), logging.NewTestLogger(t), cfg, drawer, run), &got
}

func TestConfigValidate(t *testing.T) {
	cfg := cardConfig()
	deps, _, err := cfg.Validate("")
	test.That(t, err, test.ShouldBeNil)
	test.That(t, deps, test.ShouldResemble, []string{"d"})

	noCorner := cardConfig()
	noCorner.PaperTopLeftCorner = nil
	noOrientation := cardConfig()
	noOrientation.PaperTopLeftCorner.Orientation = nil
	cornersTooClose := cardConfig()
	cornersTooClose.PaperTopRightCorner = &r3.Vector{X: 101, Y: 50}
	for name, bad := range map[string]*Config{
		"no drawer":      {PaperTopLeftCorner: card(), PaperWidthMM: 1, PaperHeightMM: 1},
		"no width":       {Drawer: "d", PaperTopLeftCorner: card(), PaperHeightMM: 1},
		"no corner":      noCorner,
		"no orientation": noOrientation,
		"corners close":  cornersTooClose,
		"fill > 1":       {Drawer: "d", PaperTopLeftCorner: card(), PaperWidthMM: 1, PaperHeightMM: 1, Fill: 1.5},
		"negative cap":   {Drawer: "d", PaperTopLeftCorner: card(), PaperWidthMM: 1, PaperHeightMM: 1, CapHeightMM: -1},
		"both fonts":     {Drawer: "d", PaperTopLeftCorner: card(), PaperWidthMM: 1, PaperHeightMM: 1, Outline: true, StrokeFont: "cursive"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := bad.Validate("")
			test.That(t, err, test.ShouldNotBeNil)
		})
	}
}

func TestParseWriteArgs(t *testing.T) {
	a, err := parseWriteArgs(map[string]any{"text": "  Ada Lovelace ", "cap_height_mm": 12.0, "preview": true})
	test.That(t, err, test.ShouldBeNil)
	test.That(t, a.Text, test.ShouldEqual, "Ada Lovelace")
	test.That(t, a.CapHeightMM, test.ShouldEqual, 12.0)
	test.That(t, a.Preview, test.ShouldBeTrue)

	_, err = parseWriteArgs(map[string]any{"text": "   "})
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "text is required")

	_, err = parseWriteArgs(map[string]any{"text": "Ada", "fill": 2.0})
	test.That(t, err, test.ShouldNotBeNil)
}

func TestBuildCLIArgs(t *testing.T) {
	off := false
	cfg := cardConfig()
	cfg.StrokeFont, cfg.Join, cfg.SpacingMM = "futural", &off, 1.5
	w, _ := newTestWriter(t, cfg, &fakeDrawer{}, "", nil)

	args := strings.Join(w.buildCLIArgs(&writeArgs{Text: "Ada"}, w.cfg.paper()), " ")
	test.That(t, args, test.ShouldContainSubstring, "--text Ada")
	test.That(t, args, test.ShouldContainSubstring, "--width-mm 85.9 --height-mm 59.2")
	test.That(t, args, test.ShouldContainSubstring, "--fill 0.8")
	test.That(t, args, test.ShouldContainSubstring, "--stroke-font futural")
	test.That(t, args, test.ShouldContainSubstring, "--no-join")
	test.That(t, args, test.ShouldContainSubstring, "--spacing-mm 1.5")

	// A per-call cap height wins over the configured sizing.
	args = strings.Join(w.buildCLIArgs(&writeArgs{Text: "Ada", CapHeightMM: 12}, w.cfg.paper()), " ")
	test.That(t, args, test.ShouldContainSubstring, "--cap-mm 12")
	test.That(t, args, test.ShouldNotContainSubstring, "--fill")

	ocfg := cardConfig()
	ocfg.Outline, ocfg.Font, ocfg.CapHeightMM = true, "Helvetica", 10
	outline, _ := newTestWriter(t, ocfg, &fakeDrawer{}, "", nil)
	args = strings.Join(outline.buildCLIArgs(&writeArgs{Text: "Ada"}, outline.cfg.paper()), " ")
	test.That(t, args, test.ShouldContainSubstring, "--outline --font Helvetica")
	test.That(t, args, test.ShouldContainSubstring, "--cap-mm 10")
	test.That(t, args, test.ShouldNotContainSubstring, "--stroke-font")
}

func TestUnknownStrokeFontFallsBackToDefault(t *testing.T) {
	cfg := cardConfig()
	cfg.StrokeFont = "timesroman"
	_, _, err := cfg.Validate("")
	test.That(t, err, test.ShouldBeNil)

	w, _ := newTestWriter(t, cfg, &fakeDrawer{}, "", nil)
	args := strings.Join(w.buildCLIArgs(&writeArgs{Text: "Ada"}, w.cfg.paper()), " ")
	test.That(t, args, test.ShouldNotContainSubstring, "--stroke-font")
}

func TestWriteDrawsAndBlocksOnDrawer(t *testing.T) {
	cfg := cardConfig()
	cfg.PaperTopRightCorner = &r3.Vector{X: 100, Y: 135.9, Z: 20}
	fake := &fakeDrawer{resp: map[string]any{"total_points": 4}}
	w, _ := newTestWriter(t, cfg, fake, layoutJSON, nil)

	resp, err := w.DoCommand(context.Background(), map[string]any{"write": map[string]any{"text": "Ada"}})
	test.That(t, err, test.ShouldBeNil)
	test.That(t, len(fake.cmds), test.ShouldEqual, 1)
	draw := fake.cmds[0]["draw"].(map[string]any)
	test.That(t, len(draw["polylines"].([]any)), test.ShouldEqual, 2)

	// The card goes with every draw, as a plain map the drawer can parse back.
	paper := draw["paper"].(map[string]any)
	test.That(t, paper["width_mm"], test.ShouldEqual, 85.9)
	test.That(t, paper["top_right_corner"].(map[string]any)["y"], test.ShouldEqual, 135.9)
	corner := paper["top_left_corner"].(map[string]any)
	test.That(t, corner["translation"].(map[string]any)["x"], test.ShouldEqual, 100.0)
	test.That(t, corner["orientation"].(map[string]any)["type"], test.ShouldEqual, "ov_degrees")
	test.That(t, resp["polylines_total"], test.ShouldEqual, 2)
	test.That(t, resp["total_points"], test.ShouldEqual, 4)
	test.That(t, resp["font"], test.ShouldEqual, "timesi (single-stroke)")
	_, hasPolylines := resp["polylines"]
	test.That(t, hasPolylines, test.ShouldBeFalse)
}

func TestWritePreviewDoesNotDraw(t *testing.T) {
	fake := &fakeDrawer{}
	w, _ := newTestWriter(t, cardConfig(), fake, layoutJSON, nil)

	resp, err := w.DoCommand(context.Background(), map[string]any{"write": map[string]any{"text": "Ada", "preview": true}})
	test.That(t, err, test.ShouldBeNil)
	test.That(t, fake.cmds, test.ShouldBeEmpty)
	test.That(t, len(resp["polylines"].([]any)), test.ShouldEqual, 2)
}

func TestWriteErrors(t *testing.T) {
	cfg := cardConfig()
	write := map[string]any{"write": map[string]any{"text": "Ada"}}

	w, _ := newTestWriter(t, cfg, &fakeDrawer{}, "", errors.New("card is 85.9x59.2mm"))
	_, err := w.DoCommand(context.Background(), write)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "card is")

	w, _ = newTestWriter(t, cfg, &fakeDrawer{err: errors.New("arm offline")}, layoutJSON, nil)
	_, err = w.DoCommand(context.Background(), write)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "arm offline")

	// A paused drawer returns with the pen up and the text unfinished; that is
	// not a written tag.
	w, _ = newTestWriter(t, cfg, &fakeDrawer{resp: map[string]any{"paused": true}}, layoutJSON, nil)
	_, err = w.DoCommand(context.Background(), write)
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "paused")

	_, err = w.DoCommand(context.Background(), map[string]any{"nope": nil})
	test.That(t, err, test.ShouldNotBeNil)
}

// foundTag is a name tag as the paper finder hands it over.
func foundTag() map[string]any {
	return map[string]any{
		"top_left_corner": map[string]any{
			"translation": map[string]any{"x": 250.0, "y": 80.0, "z": 281.0},
			"orientation": map[string]any{"type": "ov_degrees", "value": map[string]any{"x": 0.0, "y": 0.0, "z": -1.0, "th": 0.0}},
		},
		"top_right_corner": map[string]any{"x": 250.0, "y": -2.0, "z": 281.0},
		"width_mm":         82.0,
		"height_mm":        53.0,
	}
}

func TestWriteOnTheCardItBrings(t *testing.T) {
	fake := &fakeDrawer{resp: map[string]any{}}
	w, args := newTestWriter(t, cardConfig(), fake, layoutJSON, nil)

	_, err := w.DoCommand(context.Background(), map[string]any{"write": map[string]any{"text": "Ada", "paper": foundTag()}})
	test.That(t, err, test.ShouldBeNil)
	test.That(t, strings.Join(*args, " "), test.ShouldContainSubstring, "--width-mm 82 --height-mm 53")
	paper := fake.cmds[0]["draw"].(map[string]any)["paper"].(map[string]any)
	test.That(t, paper["width_mm"], test.ShouldEqual, 82.0)
	test.That(t, paper["top_left_corner"].(map[string]any)["translation"].(map[string]any)["x"], test.ShouldEqual, 250.0)
	test.That(t, paper["top_right_corner"].(map[string]any)["y"], test.ShouldEqual, -2.0)
}

func TestWithNoCardConfiguredEveryWriteMustBringOne(t *testing.T) {
	cfg := &Config{Drawer: "d"}
	_, _, err := cfg.Validate("")
	test.That(t, err, test.ShouldBeNil)

	fake := &fakeDrawer{resp: map[string]any{}}
	w, _ := newTestWriter(t, cfg, fake, layoutJSON, nil)
	_, err = w.DoCommand(context.Background(), map[string]any{"write": map[string]any{"text": "Ada"}})
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "no card")

	_, err = w.DoCommand(context.Background(), map[string]any{"write": map[string]any{"text": "Ada", "paper": foundTag()}})
	test.That(t, err, test.ShouldBeNil)
	test.That(t, len(fake.cmds), test.ShouldEqual, 1)
}

func TestABadCardInTheWriteIsRefused(t *testing.T) {
	bad := foundTag()
	delete(bad, "width_mm")
	_, err := parseWriteArgs(map[string]any{"text": "Ada", "paper": bad})
	test.That(t, err, test.ShouldNotBeNil)
	test.That(t, err.Error(), test.ShouldContainSubstring, "paper.width_mm")
}

func TestWriteCarriesItsStrokeSpeed(t *testing.T) {
	cfg := cardConfig()
	cfg.StrokeSpeedDegsPerSec, cfg.StrokeAccelerationDegsPerSecPerSec = 15, 60
	cfg.TouchPoints = 7
	fake := &fakeDrawer{resp: map[string]any{}}
	w, _ := newTestWriter(t, cfg, fake, layoutJSON, nil)
	_, err := w.DoCommand(context.Background(), map[string]any{"write": map[string]any{"text": "Ada"}})
	test.That(t, err, test.ShouldBeNil)
	draw := fake.cmds[0]["draw"].(map[string]any)
	test.That(t, draw["stroke_speed_degs_per_sec"], test.ShouldEqual, 15.0)
	test.That(t, draw["stroke_acceleration_degs_per_sec_per_sec"], test.ShouldEqual, 60.0)
	test.That(t, draw["touch_points"], test.ShouldEqual, 7)

	_, _, err = (&Config{Drawer: "d", PaperTopLeftCorner: card(), PaperWidthMM: 1, PaperHeightMM: 1, StrokeSpeedDegsPerSec: -1}).Validate("")
	test.That(t, err, test.ShouldNotBeNil)
}
