// Package textwriter implements a Viam generic service that writes a line of text on a card with the drawer.
package textwriter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/golang/geo/r3"
	"go.viam.com/rdk/logging"
	"go.viam.com/rdk/resource"
	"go.viam.com/rdk/services/generic"

	"github.com/viam-labs/portrait-drawing/drawer"
	"github.com/viam-labs/portrait-drawing/internal/verb"
	"github.com/viam-labs/portrait-drawing/pyrunner"
)

// Model is the text-writer service.
var Model = resource.NewModel("viam", "portrait-drawing", "text-writer")

// The faces Hershey-Fonts ships; python/test_text_to_polylines.py fails if the lists differ.
// The layout script exits on an unknown font, which would fail every write.
var strokeFonts = []string{
	"astrology", "cursive", "cyrilc_1", "cyrillic", "futural", "futuram",
	"gothgbt", "gothgrt", "gothiceng", "gothicger", "gothicita", "gothitt",
	"greek", "greekc", "greeks", "japanese", "markers", "mathlow", "mathupp",
	"meteorology", "music", "rowmand", "rowmans", "rowmant", "scriptc", "scripts",
	"symbolic", "timesg", "timesi", "timesib", "timesr", "timesrb",
}

func init() {
	resource.RegisterService(generic.API, Model,
		resource.Registration[resource.Resource, *Config]{
			Constructor: newTextWriter,
		},
	)
}

// Config is the text-writer service configuration. Each write goes on the
// nearest blank name tag the paper finder sees on the mat, sent along with the
// draw so the drawer's arm writes there while its own paper stays where
// portraits go. A write may carry its own card instead, as the reception
// queue's do, since the queue knows which tags its other jobs hold.
type Config struct {
	Drawer string `json:"drawer"`
	// PaperFinder finds the name tag for each write that carries no paper.
	PaperFinder string `json:"paper_finder"`
	// Fill is the fraction of the card the text fills on whichever axis binds
	// first, when no cap height is given. Default 0.8.
	Fill float64 `json:"fill,omitempty"`
	// CapHeightMM fixes the capital height instead. Text that would overflow
	// the card at that height is refused rather than drawn off the edge.
	CapHeightMM float64 `json:"cap_height_mm,omitempty"`
	// StrokeFont is a Hershey single-stroke face. Default "timesi".
	StrokeFont string `json:"stroke_font,omitempty"`
	// Outline traces TTF outlines from Font instead of a stroke font, which
	// draws hollow letters.
	Outline bool   `json:"outline,omitempty"`
	Font    string `json:"font,omitempty"`
	// Join keeps the pen down between the letters of a script face. Nil means on.
	Join      *bool   `json:"join,omitempty"`
	SpacingMM float64 `json:"spacing_mm,omitempty"`
	// StrokeSpeedDegsPerSec and StrokeAccelerationDegsPerSecPerSec cap the arm
	// while it writes, in place of the drawer's own: lettering wants slower,
	// steadier strokes than a portrait.
	StrokeSpeedDegsPerSec              float64 `json:"stroke_speed_degs_per_sec,omitempty"`
	StrokeAccelerationDegsPerSecPerSec float64 `json:"stroke_acceleration_degs_per_sec_per_sec,omitempty"`
	// TouchPoints is how many touches the drawer's touch-off makes before each
	// name, in place of its own: more follow a tag lying unevenly, such as over
	// strips of tape. 0 leaves the drawer's.
	TouchPoints int `json:"touch_points,omitempty"`
	// TouchEvery has the drawer touch off for only one name in that many and
	// write the others on the plane of its last few touch-offs, for tags lying
	// on one flat mat. 0 touches off before every name.
	TouchEvery int `json:"touch_every,omitempty"`
}

const defaultFill = 0.8

// Validate returns implicit dependencies and any config errors.
func (cfg *Config) Validate(path string) ([]string, []string, error) {
	if cfg.Drawer == "" {
		return nil, nil, resource.NewConfigValidationFieldRequiredError(path, "drawer")
	}
	if cfg.PaperFinder == "" {
		return nil, nil, resource.NewConfigValidationFieldRequiredError(path, "paper_finder")
	}
	if cfg.Fill < 0 || cfg.Fill > 1 {
		return nil, nil, fmt.Errorf("fill must be in (0, 1], got %g", cfg.Fill)
	}
	if cfg.CapHeightMM < 0 {
		return nil, nil, fmt.Errorf("cap_height_mm must be >= 0, got %g", cfg.CapHeightMM)
	}
	if cfg.SpacingMM < 0 {
		return nil, nil, fmt.Errorf("spacing_mm must be >= 0, got %g", cfg.SpacingMM)
	}
	if cfg.TouchPoints != 0 && (cfg.TouchPoints < 3 || cfg.TouchPoints > 12) {
		return nil, nil, fmt.Errorf("touch_points must be 3 to 12 (0 leaves the drawer's), got %d", cfg.TouchPoints)
	}
	if cfg.TouchEvery < 0 {
		return nil, nil, fmt.Errorf("touch_every must be >= 0, got %d", cfg.TouchEvery)
	}
	if cfg.StrokeSpeedDegsPerSec < 0 || cfg.StrokeAccelerationDegsPerSecPerSec < 0 {
		return nil, nil, errors.New("stroke_speed_degs_per_sec and stroke_acceleration_degs_per_sec_per_sec must be >= 0")
	}
	if cfg.Outline && cfg.StrokeFont != "" {
		return nil, nil, errors.New("outline and stroke_font are exclusive")
	}
	return []string{cfg.Drawer, cfg.PaperFinder}, nil, nil
}

// paperPayload is the card as a plain map, which is what a DoCommand carries.
// Built by hand because r3.Vector has no JSON tags and would come out as X/Y/Z.
func paperPayload(p *drawer.Paper) (map[string]any, error) {
	vec := func(v r3.Vector) map[string]any {
		return map[string]any{"x": v.X, "y": v.Y, "z": v.Z}
	}
	raw, err := json.Marshal(p.TopLeftCorner.Orientation)
	if err != nil {
		return nil, err
	}
	var orientation map[string]any
	if err := json.Unmarshal(raw, &orientation); err != nil {
		return nil, err
	}
	out := map[string]any{
		"top_left_corner": map[string]any{
			"translation": vec(p.TopLeftCorner.Translation),
			"orientation": orientation,
		},
		"width_mm":  p.WidthMM,
		"height_mm": p.HeightMM,
	}
	if p.TopRightCorner != nil {
		out["top_right_corner"] = vec(*p.TopRightCorner)
	}
	return out, nil
}

type commander interface {
	DoCommand(ctx context.Context, cmd map[string]any) (map[string]any, error)
}

type runner func(ctx context.Context, args ...string) ([]byte, error)

type textWriter struct {
	resource.AlwaysRebuild
	resource.TriviallyCloseable

	name   resource.Name
	logger logging.Logger
	cfg    *Config
	drawer commander
	finder commander
	run    runner
}

// sheetNameTag is the paper finder's kind for a name tag.
const sheetNameTag = "name_tag"

func newTextWriter(
	_ context.Context,
	deps resource.Dependencies,
	conf resource.Config,
	logger logging.Logger,
) (resource.Resource, error) {
	cfg, err := resource.NativeConfig[*Config](conf)
	if err != nil {
		return nil, err
	}
	drawer, err := generic.FromProvider(deps, cfg.Drawer)
	if err != nil {
		return nil, fmt.Errorf("text-writer: get drawer %q: %w", cfg.Drawer, err)
	}
	finder, err := generic.FromProvider(deps, cfg.PaperFinder)
	if err != nil {
		return nil, fmt.Errorf("text-writer: get paper_finder %q: %w", cfg.PaperFinder, err)
	}
	exePath, err := os.Executable()
	if err != nil {
		return nil, err
	}
	moduleRoot := filepath.Dir(filepath.Dir(exePath))
	pythonBin := filepath.Join(moduleRoot, ".venv", "bin", "python")
	scriptPath := filepath.Join(moduleRoot, "python", "text_to_polylines.py")
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		return pyrunner.Run(ctx, logger, pythonBin, scriptPath, args...)
	}
	return newWithClients(conf.ResourceName(), logger, cfg, drawer, finder, run), nil
}

func newWithClients(name resource.Name, logger logging.Logger, cfg *Config, drawer, finder commander, run runner) *textWriter {
	if cfg.Fill == 0 {
		cfg.Fill = defaultFill
	}
	if cfg.StrokeFont != "" && !slices.Contains(strokeFonts, cfg.StrokeFont) {
		logger.Errorf("text-writer: unknown stroke_font %q, writing in the default face; available: %s",
			cfg.StrokeFont, strings.Join(strokeFonts, ", "))
		cfg.StrokeFont = ""
	}
	return &textWriter{name: name, logger: logger, cfg: cfg, drawer: drawer, finder: finder, run: run}
}

func (w *textWriter) Name() resource.Name {
	return w.name
}

// writeArgs is the DoCommand payload for the "write" verb.
type writeArgs struct {
	Text string `json:"text"`
	// CapHeightMM and Fill override the configured sizing for this call.
	CapHeightMM float64 `json:"cap_height_mm,omitempty"`
	Fill        float64 `json:"fill,omitempty"`
	// Preview lays the text out and returns the polylines without drawing.
	Preview bool `json:"preview,omitempty"`
	// Paper is the card to write on, in place of one the paper finder would pick.
	Paper *drawer.Paper `json:"paper,omitempty"`
}

func parseWriteArgs(payload any) (*writeArgs, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}
	var a writeArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("parse payload: %w", err)
	}
	a.Text = strings.TrimSpace(a.Text)
	if a.Text == "" {
		return nil, errors.New("text is required")
	}
	if a.CapHeightMM < 0 {
		return nil, fmt.Errorf("cap_height_mm must be >= 0, got %g", a.CapHeightMM)
	}
	if a.Fill < 0 || a.Fill > 1 {
		return nil, fmt.Errorf("fill must be in (0, 1], got %g", a.Fill)
	}
	if a.Paper != nil {
		if err := a.Paper.Validate("", "paper."); err != nil {
			return nil, err
		}
	}
	return &a, nil
}

// card is the surface this write goes on: its own, or else the nearest blank
// name tag the paper finder sees.
func (w *textWriter) card(ctx context.Context, a *writeArgs) (*drawer.Paper, error) {
	if a.Paper != nil {
		return a.Paper, nil
	}
	resp, err := w.finder.DoCommand(ctx, map[string]any{"find": map[string]any{"kind": sheetNameTag}})
	if err != nil {
		return nil, fmt.Errorf("find a name tag: %w", err)
	}
	sheets, _ := resp["sheets"].([]any)
	if len(sheets) == 0 {
		return nil, errors.New("the paper finder found no blank name tag")
	}
	sheet, _ := sheets[0].(map[string]any)
	raw, err := json.Marshal(sheet["paper"])
	if err != nil {
		return nil, fmt.Errorf("marshal found name tag: %w", err)
	}
	var tag drawer.Paper
	if err := json.Unmarshal(raw, &tag); err != nil {
		return nil, fmt.Errorf("parse found name tag: %w", err)
	}
	if err := tag.Validate("", "paper."); err != nil {
		return nil, fmt.Errorf("found name tag: %w", err)
	}
	return &tag, nil
}

func (w *textWriter) buildCLIArgs(a *writeArgs, card *drawer.Paper) []string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	args := []string{
		"--text", a.Text,
		"--width-mm", f(card.WidthMM),
		"--height-mm", f(card.HeightMM),
	}
	switch {
	case a.CapHeightMM > 0:
		args = append(args, "--cap-mm", f(a.CapHeightMM))
	case a.Fill > 0:
		args = append(args, "--fill", f(a.Fill))
	case w.cfg.CapHeightMM > 0:
		args = append(args, "--cap-mm", f(w.cfg.CapHeightMM))
	default:
		args = append(args, "--fill", f(w.cfg.Fill))
	}
	if w.cfg.Outline {
		args = append(args, "--outline")
		if w.cfg.Font != "" {
			args = append(args, "--font", w.cfg.Font)
		}
	} else if w.cfg.StrokeFont != "" {
		args = append(args, "--stroke-font", w.cfg.StrokeFont)
	}
	if w.cfg.Join != nil && !*w.cfg.Join {
		args = append(args, "--no-join")
	}
	if w.cfg.SpacingMM > 0 {
		args = append(args, "--spacing-mm", f(w.cfg.SpacingMM))
	}
	return args
}

func (w *textWriter) DoCommand(ctx context.Context, cmd map[string]any) (map[string]any, error) {
	v, err := verb.Single(cmd)
	if err != nil {
		return nil, err
	}
	switch v {
	case "write":
		return w.write(ctx, cmd["write"])
	case "status":
		return map[string]any{"state": "ready"}, nil
	default:
		return nil, fmt.Errorf("text-writer: unknown verb %q; expected \"write\" or \"status\"", v)
	}
}

// write lays the text out and draws it, returning only once the drawer has
// finished and lifted the pen, which is what the reception queue relies on.
func (w *textWriter) write(ctx context.Context, payload any) (map[string]any, error) {
	a, err := parseWriteArgs(payload)
	if err != nil {
		return nil, fmt.Errorf("text-writer: %w", err)
	}
	card, err := w.card(ctx, a)
	if err != nil {
		return nil, fmt.Errorf("text-writer: %w", err)
	}
	stdout, err := w.run(ctx, w.buildCLIArgs(a, card)...)
	if err != nil {
		return nil, fmt.Errorf("text-writer: %w", err)
	}
	var layout map[string]any
	if err = json.Unmarshal(stdout, &layout); err != nil {
		return nil, fmt.Errorf("text-writer: parse python output: %w", err)
	}
	polylines, ok := layout["polylines"].([]any)
	if !ok || len(polylines) == 0 {
		return nil, errors.New("text-writer: python output has no polylines")
	}
	if a.Preview {
		return layout, nil
	}
	delete(layout, "polylines")
	layout["polylines_total"] = len(polylines)

	paper, err := paperPayload(card)
	if err != nil {
		return nil, fmt.Errorf("text-writer: %w", err)
	}
	w.logger.Infof("text-writer: writing %q, %d strokes", a.Text, len(polylines))
	draw := map[string]any{"polylines": polylines, "paper": paper}
	if w.cfg.StrokeSpeedDegsPerSec > 0 {
		draw["stroke_speed_degs_per_sec"] = w.cfg.StrokeSpeedDegsPerSec
	}
	if w.cfg.StrokeAccelerationDegsPerSecPerSec > 0 {
		draw["stroke_acceleration_degs_per_sec_per_sec"] = w.cfg.StrokeAccelerationDegsPerSecPerSec
	}
	if w.cfg.TouchPoints > 0 {
		draw["touch_points"] = w.cfg.TouchPoints
	}
	if w.cfg.TouchEvery > 0 {
		draw["touch_every"] = w.cfg.TouchEvery
	}
	resp, err := w.drawer.DoCommand(ctx, map[string]any{"draw": draw})
	if err != nil {
		return nil, fmt.Errorf("text-writer: draw %q: %w", a.Text, err)
	}
	// The drawer returns early with the pen up if it was paused; the text is
	// then on the card only in part, and the caller must not treat it as done.
	if paused, _ := resp["paused"].(bool); paused {
		return nil, fmt.Errorf("text-writer: drawer was paused while writing %q", a.Text)
	}
	maps.Copy(layout, resp)
	return layout, nil
}

func (w *textWriter) Status(_ context.Context) (map[string]any, error) {
	return map[string]any{"state": "ready"}, nil
}
