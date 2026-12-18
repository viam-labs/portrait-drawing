# portrait-drawing

A Viam module that turns a photo of a person into a line drawing and traces it
on paper with a robotic arm.

Two services work together:

- **`viam:portrait-drawing:stroke-generator`** — image in, ordered 2D polylines
  out, in paper-local millimetres.
- **`viam:portrait-drawing:drawer`** — takes polylines and draws them, lifting
  the pen between strokes.

Two more build on them: **`text-writer`** writes a line of text, such as a name
tag, through a drawer, and **`reception-queue`** runs name tags and portraits on
one arm in the right order. **`paper-finder`** looks at the drawing mat with a
camera and says where the blank cards and name tags are.

The drawer can drive the whole loop itself: pose the arm so its camera frames
the subject, take the photo, generate the strokes, and draw the result — one
DoCommand, no image data passing through your hands.

## `viam:portrait-drawing:drawer`

### Configuration

```json
{
  "arm": "arm-1",
  "paper_top_left_corner": {
    "translation": { "x": 179, "y": -196, "z": 266 },
    "orientation": { "type": "ov_degrees", "value": { "x": -0.073, "y": 0.009, "z": -0.997, "th": 172.16 } }
  },
  "paper_width_mm": 215.9,
  "paper_height_mm": 279.4,
  "home_pose": {
    "translation": { "x": 60, "y": -200, "z": 420 },
    "orientation": { "type": "ov_degrees", "value": { "x": 0, "y": 0, "z": -1, "th": 0 } }
  },
  "stroke_generator": "stroke-generator",
  "photo": "photo",
  "preview_camera": "line-preview"
}
```

| Attribute | Type | Required | Description |
|---|---|---|---|
| `arm` | string | **yes** | The arm that holds the pen. |
| `paper_top_left_corner` | pose | **yes** | The tool pose where the pen tip touches the paper's top-left corner. Its orientation is reused for every waypoint, so the pen keeps one attitude across the drawing. See [Which corner is top-left](#which-corner-is-top-left). |
| `paper_top_right_corner` | position | no | Where the pen tip touches the paper's top-right corner, as `{"x", "y", "z"}`. Sets which way the page reads; see [Which corner is top-left](#which-corner-is-top-left). |
| `paper_width_mm` | number | **yes** | Paper width. |
| `paper_height_mm` | number | **yes** | Paper height. |
| `lift_off_z_mm` | number | no | How far the pen lifts between strokes. Defaults to 5. |
| `home_pose` | pose | no | The tool pose the arm rests at between drawings. See [The rest pose](#the-rest-pose). |
| `stroke_generator` | string | no | A `stroke-generator` service. Required for `draw_image` and `capture_and_draw`. |
| `photo` | string | no | A camera the drawer triggers and reads in `capture_and_draw` — a [frame-buffer](https://github.com/viam-labs/frame-buffer) camera pointed at your real camera. |
| `preview_camera` | string | no | A frame-buffer camera the drawer pushes rendered previews into, so previews are viewable in the Viam app instead of coming back as base64. |
| `allowed_collisions` | array | no | Frame pairs the planner should not treat as a collision. See [Anything bolted to the arm](#anything-bolted-to-the-arm). |
| `input_range_override` | object | no | Per-joint limits tighter than the arm model declares, to keep planned motions inside a safe envelope. Limits can only be tightened, never loosened. |
| `line_tolerance_mm` | number | no | How far a pen-on-paper move may stray from its straight line, up and down included. Default 0.5; a rigid pen needs about 0.05. |
| `stroke_speed_degs_per_sec`, `stroke_acceleration_degs_per_sec_per_sec` | number | no | Cap the arm while the pen is on the paper or going onto it; travel between strokes runs at the arm's own. A `draw` may carry its own. |
| `touch_off` | object | no | Find the paper by touching it before each drawing. See [Finding the paper by touch](#finding-the-paper-by-touch). |
| `pen_force` | object | no | Keep each stroke's force in a range by adjusting the pen's depth as it draws. See [`pen_force`](#pen_force). |

Each stroke, from pen-down through its last point to pen-up, is planned and run
as one motion, so the arm moves through its points without stopping at each.
Stopping and starting at every point is slower, and with a force sensor on the
wrist each stop jolts it by more than a pen presses. The travel to the stroke
and the descent onto the paper stay moves of their own. Each stroke is planned
through points no more than 1 mm apart: the arm moves between planned points
by blending joint angles, which bows off a straight line, into the paper and
off it, by more the further apart the points are.
| `force_guard` | object | no | Stops a drawing when a sensor reads more force than a bare marker tip should produce. See [A cap left on the marker](#a-cap-left-on-the-marker). |

### Which corner is top-left

"Top-left" means top-left **as the person reading the page sees it**, and that
depends on where they stand. Teach both top corners so the drawer knows:

```json
"paper_top_left_corner": { "translation": { "x": 159.7, "y": -128.5, "z": 288.5 }, "orientation": { … } },
"paper_top_right_corner": { "x": 159.7, "y": 150.9, "z": 288.5 }
```

The page runs from the top-left corner toward the top-right one, and down the page
is that direction turned 90° clockwise seen from above. Any reading direction, and a
sheet taped slightly askew, comes out upright and the right way round. The drawer
warns if the taught top edge differs from `paper_width_mm` by more than 5 mm, which
usually means a corner was taught in the wrong place.

Without `paper_top_right_corner` the page runs along the arm's **+X** axis and down
toward **−Y**, so top-left is the sheet's smallest-X, largest-Y corner.

Earlier versions ran the height toward +Y, which drew every image mirrored. A config
taught for that older mapping names the corner with the smallest X and smallest Y;
re-teach it, or add `paper_height_mm` to its Y, which is the same sheet.

### Anything bolted to the arm

A wrist-mounted camera, a pen holder, a bracket — anything rigidly attached to a
link overlaps that link's geometry in *every* configuration. The planner cannot
tell that apart from a real collision, so it rejects every IK solution:

```
all IK solutions failed constraints. Failures: { self-collision constraint:
violation between arm-1:wrist_link and camera-1_origin geometries: 100.00% }
```

The `100.00%` is the giveaway: a genuine collision is pose-dependent, so it fails
some fraction of solutions. Failing all of them means the two shapes always
overlap.

Declare the pair as allowed rather than deleting the attachment's geometry —
the geometry is what stops a wrist camera from being driven into the table:

```json
"allowed_collisions": [
  { "frame1": "arm-1:wrist_link", "frame2": "camera-1_origin" }
]
```

Use the frame names exactly as the planner prints them in that error. Note that a
component's geometry hangs off its `_origin` frame, not its bare name.

Allowances apply to every move the drawer plans, travel and drawing alike.

### A cap left on the marker

A capped marker is longer and blunter than a bare tip: it reaches the paper
before the pen is all the way down, and it pushes back harder once it is there.
`force_guard` watches a `sensor` component for both. This example is for a
`viam:ufactory:ft_sensor`, whose readings are in newtons:

```json
"force_guard": {
  "sensor": "ft-sensor",
  "reading": "Fz_N",
  "max_force": 5,
  "contact_force": 1,
  "contact_margin_mm": 2
}
```

| Attribute | Type | Required | Description |
|---|---|---|---|
| `sensor` | string | **yes** | A sensor component whose readings include the force on the pen. |
| `reading` | string | **yes** | The key in the sensor's readings to watch: the axis the pen pushes along, `Fz_N` for a pen in line with the wrist. |
| `max_force` | number | **yes** | The limit while the pen is on the paper, in the sensor's own units, measured from the baseline below. Set it a little above the most you see in a normal drawing. |
| `contact_force` | number | **yes** | The limit while the pen is more than `contact_margin_mm` above the paper, where a bare tip touches nothing. Set it above what the sensor reads while the arm travels with the pen lifted. |
| `contact_margin_mm` | number | no | How far above the paper the early-contact check ends. Defaults to 2, and must be less than `lift_off_z_mm`. |
| `retreat_pose` | string | no | An `erh:vmodutils:arm-position-saver` switch the arm goes to after every finished drawing, so the sheet can be taken. Without it the arm goes to `home_pose`. A drawing that stops on a failure goes to `home_pose` instead. |

A wrist sensor reads the weight of the pen holder and its own bias even with
nothing touching — tens of newtons is normal. So every draw and every `resume`
first holds the pen 40 mm above the first stroke, averages the reading there,
and measures both limits from that baseline, in either direction. The sensor's
own zero is left alone. If those samples are all identical the draw fails
before it starts: a live sensor always has noise, and a `ft_sensor` whose
controller stream is off reads exactly zero on every axis, which would
otherwise look like a pen that never touches anything.

A sensor can also stop updating partway through a drawing, when it loses its
stream or latches an overload, and go on returning its last reading as if it
were live. So a reading that stays exactly the same for 25 polls in a row, about
half a second, stops the drawing the same way, without the `fault`: power-cycle
the arm's controller if the sensor latched an overload.

The sensor is polled every 20 ms through every move of a drawing. Each descent
is made in two moves, down to the margin and then onto the paper, so the limit
changes at a known height. When a limit is passed the arm stops, lifts the pen
straight up, and goes to `home_pose`, or `retreat_pose` without one. So does any other failure mid-drawing, a touch-off refused for its slope included. `status` then reports the job as
`failed` with a `fault` that says which limit was passed, and it stays
resumable: `resume` redraws the stroke that tripped.

| `fault` | Limit passed | What to do before `resume` |
|---|---|---|
| `excess_force` | `contact_force`, before the pen should have reached the paper | Take the cap off the marker. |
| `pressing_too_hard` | `max_force`, with the pen on the paper, or during [touch off](#finding-the-paper-by-touch) | Check the sheet is lying flat and the paper height is right. |
 A sensor that
cannot be read fails the drawing the same way, without the `fault`, since an
unreadable guard is not guarding anything.

Every draw that ends — a portrait or a name tag, finished, paused or failed —
logs what the force did over its baseline, and `status` keeps the latest as
`last_force`:

```json
"last_force": {
  "baseline": -18.2,
  "pen_down": { "mean": 1.9, "peak": 3.4, "samples": 5210 },
  "strokes": { "mean": 2.1, "peak": 3.4, "samples": 4630 },
  "lifted": { "mean": 0.3, "peak": 0.8, "samples": 1480 }
}
```

`strokes` is the part of `pen_down` read while drawing strokes, without the
descents and the touch-off's steps; `reuse_force_tolerance` is judged on its mean.

`pen_down` is what `max_force` is held to and `lifted` what `contact_force` is,
so these are the numbers to set them from: start with both limits generous,
draw with the cap off, and bring each down to a margin above its `peak`.

### Finding the paper by touch

A pen with no give has a few tenths of a millimetre between not touching and
pressing hard, less than a sheet tilts across its width or the pen shifts in
its holder. `touch_off` measures where the paper is before each drawing, with
the arm still, where the wrist sensor is precise:

```json
"touch_off": { "force": 0.8, "press_mm": 0.2 }
```

At three of the drawing's own points, spanning as much of it as they can, so
each touch lands on the sheet and its dot is drawn over, the pen stops 1 mm above the
paper's configured height, takes a still reading, and steps down until the force
reaches `force`: 0.2 mm at a time, then 0.05 mm once it first feels the paper,
so a stiff surface is not overshot. The height is interpolated between the last
two steps, since rounding each touch to a step would read as tilt. The drawing
goes on the plane through the three touches, its pen-down moves `press_mm` below
it so the pen stays on wherever the sheet dips. A drawing resuming on the same
sheet keeps its plane.

| Attribute | Type | Required | Description |
|---|---|---|---|
| `force` | number | no | What counts as touching, over the still reading. Default 1.5. Must be below `force_guard.max_force`. |
| `press_mm` | number | no | How far below the touched plane the pen draws. Default 0.2; each 0.1 mm is about 1 N with a felt tip on card. A firmer nib is stiffer, so start lower. |
| `start_above_mm` | number | no | Where each touch starts stepping down, above the configured height. Default 1. A touch that meets the paper on its first step starts again this much higher, up to 5 mm above the configured height. |
| `step_mm`, `fine_step_mm` | number | no | Steps before and after the pen first feels the paper. Default 0.2 and 0.05. |
| `max_depth_mm` | number | no | How far below the configured height a touch may go before it gives up. Default 1.5. |
| `max_tilt_mm_per_100mm` | number | no | The steepest plane the touches may fit before the drawing is refused as a sheet lying on something. Default 1. The top card of a spring-loaded stack held down at one end by a feed roller slopes by design; on armfarm07's card dispenser that is about 4. |
| `points` | int | no | How many touches. Three fix a plane. More, up to 12, follow a surface that rises and falls between them, such as a tag lying over strips of mounting tape: the drawing goes on a least-squares plane through them plus each touch's height off it, blended between touches. Each costs about 3 s. Default 3; a `draw` may carry its own as `touch_points`. |
| `reuse_force_tolerance` | number | no | For draws carrying `touch_every`: how far a draw's mean stroke force may be from that of the draws that touched off first, in the sensor's units, before the next draw touches off again whatever the count. Default 1, about 0.1 mm of pen height with a felt tip on card. |

A `draw` may carry `touch_every`, for sheets that lie anywhere on one flat
mat, such as name tags:

```json
{"draw": {"polylines": [...], "paper": {…}, "touch_every": 10}}
```

Only one such draw in that many touches off. The others go on a least-squares
plane through the last 6 touch-offs made this way, with no touches of their
own, which saves about 3 s a touch. A draw touches off regardless when:

- its drawing lies more than 30 mm outside everything touched so far, where the
  plane would be a guess;
- the last draw on a reused plane stopped early, or its mean stroke force was
  more than `reuse_force_tolerance` from the usual;
- its sheet's configured height is more than 0.5 mm from the mat's;
- the module has restarted or the drawer was reconfigured.

A touch-off whose middle touch sits more than 0.2 mm off the plane of those
before it drops them: the mat or the pen has moved. A reused plane knows
nothing of what lies under one sheet, such as a strip of tape: that name is
written at the mat's height, and only the next one touches off. Draws without
`touch_every`, such as portraits, touch off every time and leave the mat's
plane alone.

It needs `force_guard`. The arm crosses between touches 40 mm above the paper
and comes straight down to each, since a free move that also descends can dip
below its end on the way. It zeroes the force only once two readings in a row
agree, since the reading drifts for a moment after that drop. Every move down is guarded as in a drawing, so a capped
pen meets the paper on its way to the start of a touch and trips there; the lift
after each touch is not, since moving away can only ease the force. A touch that
feels nothing, or a plane steeper than `max_tilt_mm_per_100mm`, fails the drawing. The
log reports each touch and the plane's slope.

### `pen_force`

Touch-off puts the pen at the right depth to start with; `pen_force` keeps it
there. After each stroke the drawer averages the force over it. Below `min`, the
pen goes `step_mm` deeper for the strokes that follow and the stroke is drawn
once more; above `max`, it goes `step_mm` shallower. One stroke's average holds
hundreds of readings, so it sees past the 1–3 N jolts of a moving arm that no
single reading can. Strokes under 20 mm are not judged: much of their move is
the pen coming down and going up, which reads light. Each drawing starts from
its own touch-off, with no adjustment.

```json
"pen_force": { "min": 1.2, "max": 3.0 }
```

| Attribute | Type | Required | Description |
|---|---|---|---|
| `min`, `max` | number | yes | The range a stroke's mean force over the baseline must stay in. A moving arm reads about 0.8 N with the pen in the air, so `min` goes above that. `max` must be below `force_guard.max_force`. |
| `step_mm` | number | no | How far the pen moves after a stroke out of range. Default 0.1. |
| `max_adjust_mm` | number | no | The most it moves either way in all. Default 0.5. |

It needs `force_guard`. The log reports each stroke out of range and, at the
end, where the pen finished and how many strokes were drawn again.

### The rest pose

`home_pose` is where the arm lives between drawings: it returns there when a
drawing pauses, or finishes without a `force_guard.retreat_pose`, `go_home` sends it there, and `capture_and_draw`
moves there before triggering the photo so the arm is out of the camera's view.
Teach it by jogging the arm to where it should park and copying the tool pose
from the arm's card in the app:

```json
"home_pose": {
  "translation": { "x": 60, "y": -200, "z": 420 },
  "orientation": { "type": "ov_degrees", "value": { "x": 0, "y": 0, "z": -1, "th": 0 } }
}
```

Without it, `capture_and_draw` shoots with the arm wherever it happens to be
and logs a warning, and `go_home` returns an error.

### `capture_and_draw`

The whole loop in one command. The arm moves to the rest pose, the `photo`
camera is triggered (it owns the countdown), and the resulting photo goes
through the stroke generator and onto the paper.

```json
{"capture_and_draw": {}}
```

All the stroke options below are accepted here too. Set `preview` first — the
arm still moves to the rest pose and the photo is taken, but it stops there:

```json
{"capture_and_draw": {"preview": true}}
```

| Option | Type | Description |
|---|---|---|
| `recapture` | bool | Take a new photo. Defaults to true. Set false to use the frame the `photo` camera already holds. |

**`recapture: false` is what makes tuning practical.** A default
`capture_and_draw` takes a fresh photo every time, so two previews with
different stroke settings are comparing two different photographs. Shoot once,
then iterate against that one frame:

```json
{"capture": {}}
```
```json
{"capture_and_draw": {"recapture": false, "preview": true}}
```

It also fixes self-portraits from the app: triggering `capture_and_draw` by hand
puts you at the keyboard three seconds later, not in front of the camera. Take
the photo when you are in frame, then draw it. Triggering by gesture does not
have this problem — you are already in frame when it fires.

With `recapture: false` the arm does not move to the rest pose first, since
there is no photo to stay out of.

### `draw_image`

Same thing, but you supply the photo instead of the arm taking it.

```json
{"draw_image": {"image_b64": "/9j/4AAQ…"}}
```

### Stroke options

Accepted by both `capture_and_draw` and `draw_image`:

| Option | Type | Description |
|---|---|---|
| `margin_mm` | number | Blank border around the drawing. Defaults to 40. |
| `rotate` | 0/90/180/270 | Rotation applied to the image. Ignored unless `auto_rotate` is false. |
| `auto_rotate` | bool | Picks between 0° and 90° to fill the paper best. Defaults to true. |
| `mirror` | bool | Mirror horizontally — useful when the camera faces the subject. |
| `preview` | bool | Render the strokes instead of drawing them. The arm never touches the paper. |
| `preview_px_per_mm` | number | Preview resolution. Defaults to 2, so US Letter renders at 432×558. |

### Previewing before you commit

`preview: true` generates the strokes and renders them **in paper coordinates** —
what the pen will actually trace, not what the camera saw. A drawing can take
several minutes of arm motion, so it is worth a look first.

The render is pushed to `preview_camera` on **every** drawing, not only on
previews, so during the minutes an arm spends drawing, the panel shows what it
is drawing rather than whatever was previewed last.

With `preview_camera` configured, the render is pushed there and you watch it in
the app's camera panel:

```json
{"preview": true, "polyline_count": 128, "total_points": 4310, "preview_camera": "line-preview"}
```

Without one, the PNG comes back as base64 in `preview_png_b64` instead.

If the result looks too sparse or too dense, tune the stroke-generator's
`detail` and `face_detail` and preview again. When it looks right, run the same
command without `preview`.

### `draw`

Draws polylines you supply directly, in paper-local mm with `(0, 0)` at the
top-left corner. This is what the other verbs call underneath.

```json
{"draw": {"polylines": [[[0, 0], [10, 5]], [[20, 20], [25, 30]]]}}
```

`start_at` skips the polylines before that index, for carrying on a job whose
earlier strokes are already on the paper — after a restart, say, when the drawer
no longer holds the job itself:

```json
{"draw": {"polylines": [...], "start_at": 37}}
```

`paper` draws on another surface instead of the configured one, for a service
with its own workspace under this arm. It takes the same fields as the config,
without the `paper_` prefix:

```json
{"draw": {"polylines": [...], "paper": {
  "top_left_corner": {"translation": {…}, "orientation": {…}},
  "top_right_corner": {"x": 0, "y": 0, "z": 0},
  "width_mm": 85.9, "height_mm": 59.2
}}}
```

This is how the [`text-writer`](#viamportrait-drawingtext-writer) puts a name
on a name tag beside the portrait paper.

### `status`

A drawing runs for minutes with the DoCommand that started it still outstanding,
so this is how you find out what is happening — or whether anything is.

```json
{"status": {}}
```
```json
{
  "state": "drawing",
  "drawing": true,
  "started_at": "2026-08-27T18:37:51Z",
  "elapsed_sec": 102,
  "polylines_total": 138,
  "polylines_done": 35,
  "points_total": 1590,
  "percent": 25
}
```

`state` moves through `idle` → `moving_to_home_pose` → `capturing` →
`generating_strokes` → `drawing` → `done`, or ends at `canceled` or `failed`
(with `last_error`, and `fault` when the cause is one a person can clear, such
as `excess_force` or `pressing_too_hard` from the
[`force_guard`](#a-cap-left-on-the-marker)). The
counts appear once drawing starts.

Readable while a drawing is in flight: `executeDraw` holds the draw slot but not
the mutex, so this does not queue behind it.

### `pause` and `resume`

For sharing the arm: a portrait can make way for a quick, urgent job — a name
tag — and then carry on.

```json
{"pause": {}}
```

`pause` lets the polyline being drawn finish, lifts the pen, returns to the rest
pose, and only then responds, so the arm is free for something else as soon as
the call returns. The response is the `status` shape with `"paused": true` and
`next_polyline`. With nothing running it returns `{"paused": false}`.

```json
{"resume": {}}
```

`resume` carries on the held job from `next_polyline`. The drawer holds a job
whenever one was interrupted — by `pause`, `cancel`, or a failure part-way, in
which case the stroke that failed is redrawn — until a draw finishes, and
`status` shows `"resumable": true` while it does. `capture_and_draw` and
`draw_image` jobs resume the same way. The held job lives in memory: after a
restart, resend the polylines with `draw` and `start_at`. A `draw` with a
`paper` override also replaces the held job, so a portrait paused on the drawer
directly cannot be `resume`d once a name tag has been drawn in between; resend
it with `start_at` instead, as the reception queue does.

### `cancel` and `go_home`

`cancel` aborts whatever is drawing and stops the arm, leaving the job resumable.
`go_home` moves to the rest pose. Only one draw runs at a time — starting a second
returns an error telling you to cancel or pause the first.

```json
{"cancel": {}}
```

## `viam:portrait-drawing:stroke-generator`

Turns a photo into polylines. It holds no state and has no dependencies, so it
is safe to call directly while tuning.

Strokes come from a small neural line-drawing model
([informative-drawings](https://carolineec.github.io/informative_drawings/),
CVPR 2022, MIT) rather than from edge detection. That is not a preference for
neural methods; edge detectors can only trace contrast that physically exists,
so on a face they either fragment into texture where contrast is weak or follow
shadow boundaries where it is strong. The model completes a line through a
low-contrast stretch because it has learned that faces have lines there.

`first_run.sh` downloads the model. Unlike the face detector there is no
fallback: it is the extraction stage itself, so a missing model is an error
rather than degraded output.

### Configuration

Every attribute is optional; the defaults are tuned for portraits.

| Attribute | Type | Description |
|---|---|---|
| `style` | string | `lines` (default) traces the photo directly. `sketch` draws a cleaner, hand-sketched portrait — see [The sketch style](#the-sketch-style). The attributes below tune `lines` only. |
| `min_face_fraction` | number | `sketch` only. Rejects a photo whose largest face is narrower than this share of the photo's shorter side, so an empty frame returns an error instead of drawing a face from the background. Default `0.12`. |
| `max_strokes` | int | Both styles. Caps the number of strokes, since each one costs the arm about a second of pen lift and travel. The shortest go first; in `sketch` the landmark-drawn eyes, lips, brows and glasses are always kept. Default `110`; `0` removes the cap. `python/estimate_draw_time.py` estimates drawing time for a polyline set. |
| `join_mm` | number | Both styles. Draws consecutive strokes as one where the next starts within this distance of where the last ended. Default `0.75`. |
| `size` | int | Long side, in pixels, the model sees. Larger recovers finer features — lashes, nostrils — at a roughly linear cost in strokes. Default `768`. |
| `clahe` | number | Local contrast lift before the model runs. Default `2.0`; `0` disables. |
| `sigma` | number | Smoothing of the model response before ridges are traced. Default `2.2`. |
| `low`, `high` | number | Hysteresis bounds on ridge strength. Default `4` and `12`. |
| `prune` | int | Spur pruning iterations. Default `20`. |
| `min_len` | int | Shortest stroke kept. Default `36`. |
| `smooth`, `min_dist` | number | Curve simplification and minimum spacing between retained points. |
| `isolate_subject` | bool | Remove the background. Default true. |
| `max_depth_mm`, `min_depth_mm` | number | Depth band for background removal, used only when a depth frame is supplied. Default `1500` and `0`. |
| `crop_face` | bool | Crop to the subject before tracing. Default false. See [Framing](#framing). |
| `crop_above`, `crop_below`, `crop_sides` | number | Crop margins in multiples of the detected face box. Default `1.2`, `2.0`, `1.5`. |

### Why hysteresis rather than a threshold

The model draws facial features more faintly than hair and silhouette. A single
threshold either loses the features or admits noise everywhere else — there is
no value that does both. So strokes are traced as ridges in the model's
greyscale response, and kept by *connection*: any ridge above `low` that reaches
one above `high` survives. A faint lip contour is kept because it joins a strong
jawline, which no per-pixel threshold can express.

Tracing ridges directly also means the centreline is found rather than
reconstructed. Binarising and thinning slices through a soft stroke's shoulders
and leaves a dashed line that has to be closed back up, which merges neighbouring
strokes into blobs.

### Background removal

Two strategies, and depth wins when it is available.

`isolate_subject` alone segments on colour with GrabCut, which cannot separate
dark hair from dark clutter behind it — they are the same colour, so it merges
them into one foreground blob and keeps the lot.

Supply `depth_b64` and the subject is segmented by **distance** instead, which
is indifferent to that. A [frame-buffer](https://github.com/viam-labs/frame-buffer)
camera in front of a depth camera latches colour and depth together, and the
drawer passes both through.

```json
{ "max_depth_mm": 1500, "min_depth_mm": 350 }
```

The near bound matters as much as the far one on an arm-mounted camera: the pen
and its holder sit a few hundred millimetres from the lens, well in front of any
sitter, and are drawn into every portrait otherwise. Both bounds are fixed
properties of the rig, so they are set once and left alone.

Pixels with no depth reading are excluded rather than treated as near — a
dropout is unknown, not close.

### The sketch style

`"style": "sketch"` draws a portrait the way a person would sketch it rather than
tracing every edge in the photo. Faces traced directly pick up skin texture and
lighting, which reads as wrinkles and stubble on paper; this style was tuned against
real lobby photos and hand tracings to avoid that.

- **The face is cropped and cartoonized first** (AnimeGAN `face_paint`), which smooths
  skin and evens out lighting. Lines are then extracted from the cartoon with the same
  line model `lines` uses, so the nose, cheekbones and mouth area keep the person's
  actual shapes.
- **Short fragments are held to a stricter minimum where they read as clutter**:
  under the eyes, which otherwise looks tired, and on clothing patterns. Parallel
  dashes along one lock of straight hair are thinned to the longest.
- **Eyes, lips, brows, glasses, a cap and its lettering, and facial hair are drawn
  from MediaPipe face landmarks and segmentation**, because extracted lines get
  exactly those wrong in ways people notice first. Curly hair and full beards keep the
  extracted short strokes, which carry their texture.
- **Strokes are simplified to what a pen can resolve and ordered nearest-first** to
  keep pen-up travel short. Nothing is dropped to save drawing time.
- **It needs a face, close to the camera.** A photo with no face fails with
  `sketch style: no face found in the photo`, and one whose largest face is
  narrower than `min_face_fraction` of the frame fails with
  `no face close enough to the camera`. Measured on a 1280×720 arm camera, a
  visitor in front of it was 0.24–0.37 and a face on the far wall 0.03, which is
  what the 0.12 default sits between. A different camera or distance shifts
  these, so re-measure when it changes.
- **It costs more**: a few seconds per photo on a laptop, and about 28 MB of extra
  models that `first_run.sh` downloads. A failed download disables only this style.

The `lines` tuning attributes, `isolate_subject` and the depth band do not apply to
`sketch`; it does its own cropping and segmentation.

### `generate`

```json
{"generate": {
  "image_b64": "/9j/4AAQ…",
  "depth_b64": "REVQVEhNQVA…",
  "paper_width_mm": 215.9,
  "paper_height_mm": 279.4,
  "margin_mm": 40
}}
```

`depth_b64` is an optional Viam `DEPTHMAP` frame aligned to the photo. Returns
`{"polylines": [[[x, y], …], …]}` in paper-local mm — exactly the shape the
drawer's `draw` verb accepts.

## `viam:portrait-drawing:text-writer`

Writes a line of text on a card — a name on a name tag — through a drawer. It
lays the text out as polylines in card-local mm, hands them to the drawer's
`draw` verb along with where the card is, and returns when the drawer does,
pen up. That blocking contract is what the reception queue's `name_tag_writer`
expects, so this service is the one to name there.

The card is a name tag on the mat, wherever it lies. Before each write the
writer asks its `paper_finder` for the nearest blank name tag and carries that
tag's corners into the draw; the drawer's paper stays where portraits go. With
no blank tag on the mat the write is refused. There is no taught card position.

### Configuration

```json
{
  "drawer": "drawer",
  "paper_finder": "paper-finder"
}
```

| Attribute | Type | Required | Description |
|---|---|---|---|
| `drawer` | string | **yes** | The `drawer` whose arm writes the card. |
| `paper_finder` | string | **yes** | The [`paper-finder`](#viamportrait-drawingpaper-finder) that picks the name tag for each write that carries no `paper`. |
| `fill` | number | no | Fraction of the card the text fills on whichever axis binds first. Default `0.8`. A long name is limited by the card's width, a short one by its height. |
| `cap_height_mm` | number | no | Fix the capital height instead of filling. Text that would overflow the card at that height is refused rather than drawn off the edge. |
| `stroke_font` | string | no | A single-stroke [Hershey](https://en.wikipedia.org/wiki/Hershey_fonts) face. Default `timesi`, Hershey's Times Italic; `timesr` is its upright, `rowmans` a lighter serif, `futural` a plain sans, `cursive` a joined-up script. A name Hershey-Fonts does not ship logs an error and writes in the default. |
| `join` | bool | no | Keep the pen down between the letters of a script face, so a word is one stroke. Default true. Word spaces stay as lifts. |
| `outline` | bool | no | Trace TTF outlines from `font` instead of a stroke font. A TTF describes the boundary of each letter, so this draws hollow letters, at three times the points. |
| `font` | string | no | TTF family for `outline`. Default tries Helvetica, then its metric-compatible clones. |
| `spacing_mm` | number | no | Spacing of the points along each stroke. Default `2`. |
| `stroke_speed_degs_per_sec`, `stroke_acceleration_degs_per_sec_per_sec` | number | no | Sent with each write's draw, in place of the drawer's: lettering wants slower, steadier strokes than a portrait. |
| `touch_points` | int | no | Sent with each write's draw: how many touches the drawer's touch-off makes before each name, in place of its own. More follow a tag lying unevenly, such as over strips of tape, without slowing portraits. 3 to 12; 0 leaves the drawer's. |
| `touch_every` | int | no | Sent with each write's draw: the drawer touches off for only one name in that many, and writes the others on the plane of its last few touch-offs. For tags lying flat on one mat, with nothing under them. A name whose stroke force is off the usual has the next one touch off regardless; see the drawer's `touch_off`. 0 touches off before every name. |

One drawer serves both surfaces. The queue pauses a portrait before a tag is
written, the writer draws on the card through the same drawer, and the drawer
returns to its rest pose after each.

Sizing is in the writer's hands rather than the caller's because the tag's
size is fixed and the names are not: with `fill`, "Ada Lovelace" and "Al" each take as
much of the card as they can, which is not the same height.

### `write`

```json
{"write": {"text": "Ada Lovelace"}}
```

| Option | Type | Description |
|---|---|---|
| `text` | string | What to write. Required. |
| `cap_height_mm`, `fill` | number | Override the configured sizing for this call. |
| `preview` | bool | Lay the text out and return the polylines without drawing. |
| `paper` | object | The card to write on this time instead of one the writer's `paper_finder` would pick, in the drawer's `paper` form. The queue sends the name tag its own `paper_finder` found, which no other job holds; a bare `write` takes the nearest blank tag without that check. |

Returns the drawer's response plus the layout: `font`, `cap_mm`, the inked
`bbox_w_mm` x `bbox_h_mm`, and `polylines_total`. A drawer that is paused
part-way returns with the pen up and the text unfinished; the writer reports
that as an error rather than a written tag.

`python/text_to_polylines.py` does the layout and runs on its own, which is
the quick way to check a font or a size without an arm:

```bash
.venv/bin/python python/text_to_polylines.py --text "Ada Lovelace" --width-mm 85.9 --height-mm 59.2
```

## `viam:portrait-drawing:reception-queue`

Runs a reception desk's jobs on one arm: name tags and other short text cards,
which a visitor needs before their host arrives, and portraits, which can wait
until they leave. It owns the order; the drawer and the name-tag writer each
just do one job when asked.

### Configuration

```json
{
  "drawer": "drawer",
  "stroke_generator": "stroke-generator",
  "photo": "visitor-photo",
  "name_tag_writer": "text-writer",
  "name_tag_command": { "write": { "text": "{name}", "cap_height_mm": 12 } },
  "paper_width_mm": 101.6,
  "paper_height_mm": 152.4,
  "margin_mm": 8
}
```

| Attribute | Type | Required | Description |
|---|---|---|---|
| `drawer` | string | **yes** | The `drawer` that draws portraits. |
| `stroke_generator` | string | **yes** | Turns each portrait photo into strokes when it is queued. |
| `photo` | string | no | A [frame-buffer](https://github.com/viam-labs/frame-buffer) camera over the visitor-facing webcam. `enqueue_portrait` without `image_b64` draws the frame it holds, then clears it. |
| `name_tag_writer` | string | no | A service that writes a name tag, such as a [`text-writer`](#viamportrait-drawingtext-writer). `enqueue_text` jobs go to it too. Without it, both are refused. |
| `name_tag_command` | object | no | The DoCommand sent to `name_tag_writer`; every `{name}` in a string value is replaced with the visitor's name. Default `{"write": {"text": "{name}"}}`. |
| `paper_width_mm`, `paper_height_mm`, `margin_mm` | number | no | Portrait paper geometry, which must match the drawer's. Default a 4×6 in card with an 8 mm margin. |
| `state_file` | string | no | Where jobs are saved. Default a file named after the service in `$VIAM_MODULE_DATA`. |
| `paper_finder` | string | no | A `paper-finder` that picks a blank sheet off the mat for each job. See [Sheets on a mat](#sheets-on-a-mat). Without it, portraits go on the drawer's own fixed paper and the writer finds each name tag itself. |
| `card_dispenser` | object | no | Portraits are drawn on the top card of a card dispenser, the drawer's own paper, and the card is then fed out, bringing up the next: `{"motor": "feed-motor", "feed_sec": 2.5, "back_sec": 0.3, "power": 1, "paper_width_mm": 86.3, "paper_height_mm": 120.5, "margin_mm": 2, "enabled": true}`. The motor runs forward for `feed_sec` to push the drawn card out, then backward for `back_sec` to pull back the next card, which friction drags a little way out with it, then stops. `power` defaults to 1: less does not push a card all the way out. A motor on a remote part goes by its own name (`feed-motor`), not `remote:feed-motor`. The paper size and margin size portraits for the box's drawing area, in place of the queue's own, which stay for the mat. Set `enabled` to false to put portraits back on the mat with `paper_finder` while keeping the motor's settings. Name tags use `paper_finder` either way. If a feed fails, portraits wait for `resume` and `status` reports `needs_paper` for `card` with the error. `{"feed_card": {}}` runs one feed by hand, to clear a spoiled card or tune the timing; it refuses while a job is being drawn. |

### Sheets on a mat

With `paper_finder` set, each job asks it for the nearest blank sheet of its
kind just before it starts: a card for a portrait, a name tag for a name tag or
text job. The sheet goes with the draw as its `paper`, and with the writer's
command as `paper` in its payload, so `name_tag_writer` must accept one, as
`text-writer` does.

- **A job keeps its sheet.** A portrait paused for a name tag, or interrupted by
  a restart, resumes on the same card, not on whichever is nearest by then.
  A sheet an unfinished portrait owns is never handed to another job, even if
  it has too little on it to look used yet.
- **No sheet, no start.** When the finder has no blank sheet of a kind, or
  fails, jobs needing that kind wait, and `status` says so in `needs_paper`:
  `[{"kind": "card", "since": "…"}]`, with an `error` if the finder failed. Jobs
  needing the other kind carry on, so a missing name tag does not hold up a
  portrait. Send `resume` once paper is down, and they look again.
- **No swap wait.** A used sheet is never picked again, so the 8 s swap wait
  below is off.
- **A retried card gets a fresh tag**, since the one it failed on may be part
  written. A retried portrait that had begun goes back to its own card.

### Pausing

`pause` is for when something is wrong at the desk: a capped pen, no paper, a
pen to change. It stops the arm where it is, without finishing the stroke or
the letter, and nothing starts until `resume`.

- **A name tag or text card it interrupts goes back to the front** of the
  queue, queued rather than failed. Its sheet may be part-written, so
  it gets a fresh one.
- **A portrait it interrupts is `paused`** on its own sheet and, on `resume`,
  carries on from the stroke it stopped on, redrawing that stroke from its start.
- **New jobs still queue**; they just wait.
- **`go_home` sends the arm to the drawer's rest pose**, and only works while
  paused, so it never fights a job for the arm.
- **The pause is saved**, so a restart stays paused.

The queue also pauses itself when the drawer's
[`force_guard`](#a-cap-left-on-the-marker) stops a job, since every job after it
would only trip the guard again. After any failed job it reads the drawer's
`status`; if that names a `fault`, the job is handled as if `pause` had stopped
it instead of being failed: a card goes back to the front, a portrait resumes by
redrawing the stroke that tripped. Other failures still fail the job and the
queue carries on.

`status.paused.reason` says why the queue is paused, and `error` carries the
drawer's message for a fault pause:

| `reason` | Paused by | What to do before `resume` |
|---|---|---|
| `operator` | `pause` | Whatever it was paused for. |
| `excess_force` | the force guard, before the pen reached the paper | Take the cap off the marker. |
| `pressing_too_hard` | the force guard, with the pen on the paper | Check the sheet is lying flat and the paper height is right. |

### Behavior and caveats

- **Cards first.** A waiting name tag or text job always runs before any
  portrait. If a portrait is drawing when one arrives, the queue `pause`s the
  drawer — the stroke in progress finishes and the arm returns to rest — writes
  the card, and then resumes the portrait from the next stroke.
- **8 seconds to swap the sheet.** After a job leaves its card or portrait
  paper marked — done, failed, or canceled mid-draw — the next job on that same
  surface waits 8 s from then so the sheet can be replaced. A job on the other
  surface does not wait, so a card can be written while the portrait paper is
  swapped. A paused portrait keeps its sheet, and so does a failed portrait
  retried straight away. The wait is not kept across a restart.
- **The name-tag writer must block until it is done.** The queue treats the
  writer's DoCommand returning as "the tag is finished and the pen is up", and
  resumes the portrait straight after.
- **The photo is never stored.** `enqueue_portrait` sends it to the stroke
  generator and keeps only the strokes; strokes are dropped once the portrait is
  drawn or canceled. A photo read from `photo` is cleared off the camera
  afterwards, even when it is rejected (for example, no face big enough).
- **Taking the photo is the caller's job.** Call `capture` on the `photo` camera
  (its `delay_sec` is the countdown), let the visitor review the held frame, and
  then call `enqueue_portrait`. To retake, just `capture` again.
- **A restart picks up where it stopped.** Jobs are saved after every change, and
  an active portrait's progress every couple of seconds, so after a restart it
  resumes within a stroke or two of where the pen stopped.
- **Failures wait for a person.** A failed job stays `failed` with its error, and
  `retry_job` puts it back — a portrait from the stroke it stopped at, a name tag
  or text card from the start. Text can't resume mid-letter, so a card
  interrupted by a restart is failed rather than rewritten over the partly
  written card; a retry goes on a fresh tag.

### DoCommand

| Verb | Payload | Returns |
|---|---|---|
| `enqueue_portrait` | `{"name": "Ada", "visitor": {…}}`, plus `"image_b64": "…"` to send the photo instead of reading `photo` | `{"job_id", "position"}` |
| `enqueue_name_tag` | `{"name": "Ada Lovelace", "visitor": {…}}` | `{"job_id", "position"}` |
| `enqueue_text` | `{"text": "Welcome", "cap_height_mm": 12, "fill": 0.6, "visitor": {…}}`; sent to the writer as `{"write": {"text", "cap_height_mm", "fill"}}`, bypassing `name_tag_command` | `{"job_id", "position"}` |
| `status` | `{}` | `{"active", "waiting", "finished"}`, each a job summary, `paused: {"since", "reason", "error"}` while paused (see [Pausing](#pausing)), and `needs_paper` while jobs wait for a sheet |
| `job` | `{"job_id": "…"}` | one job: `state` (`queued`, `active`, `paused`, `done`, `failed`, `canceled`), `position` while waiting, `polylines_done`/`polylines_total` for portraits, `text` for text jobs |
| `cancel_job` | `{"job_id": "…"}` | the job, now `canceled`; an active portrait or card is stopped |
| `retry_job` | `{"job_id": "…"}` | the job, back in the queue |
| `pause` | `{}` | `status`; stops the arm at once and holds every job. See [Pausing](#pausing). |
| `resume` | `{}` | `status`, after lifting a pause; jobs waiting for paper look again too |
| `go_home` | `{}` | the drawer's `go_home` response; only while paused |

`visitor` is stored with the job and returned in summaries, for whatever tells the
visitor their portrait is ready.

## `viam:portrait-drawing:paper-finder`

Finds portrait cards and name tags lying on the drawing mat, from a camera
photo taken at one survey pose, and returns each as a `paper` the drawer's
`draw` verb takes. Cards are told from tags by the first of these that can
say:

1. **Size**, once calibrated: a tag's backing is about 88 x 60 mm, a card
   102 x 152 mm (both from the configured sizes). A sheet that measures as
   neither goes on to the next test.
2. **The Viam logo**: a sheet with it printed on is a tag. One without may
   still be a tag of a design that lacks it.
3. **Colour**: a card is white all over, a tag a coloured label inside a white
   border, whatever the colour.

So a white-label tag needs a calibration or the logo; `look`, which runs
uncalibrated, finds it only by its logo. Each sheet's `kind_by` says which test
settled it. A tag reads the way its logo does, wherever the logo sits on the
label.

Pixels become arm positions through a homography fitted by `calibrate`: the
drawer draws a small cross at each of `calibration_points` on paper laid over
the mat, each as a drawing of its own so it touches off on its own sheet, and
the finder photographs them from the survey pose and matches each
cross to the point that drew it. The fit is saved in the module's data
directory, so it survives restarts; run it again when the mat, the camera or
the survey pose moves. A new pen holder that keeps the pen on the same axis
only needs `pen_down_z` updating; one that moves the tip sideways needs a new
calibration too, which then takes the offset into account.

### Configuration

```json
{
  "camera": "cam",
  "source_name": "color",
  "survey_pose": "mat-view",
  "drawer": "drawer",
  "tool_orientation": { "type": "ov_degrees", "value": { "x": 0.039, "y": -0.030, "z": -0.999, "th": -39.1 } },
  "pen_down_z": 290,
  "calibration_points": [
    { "x": 150, "y": -200 }, { "x": 150, "y": 0 }, { "x": 150, "y": 200 },
    { "x": 330, "y": -200 }, { "x": 330, "y": 200 }, { "x": 240, "y": -60 }
  ]
}
```

| Attribute | Type | Required | Description |
|---|---|---|---|
| `camera` | string | **yes** | The camera that photographs the mat. |
| `source_name` | string | no | Which of the camera's images to use when it returns several, such as a RealSense's `color`. |
| `survey_pose` | string | no | An `erh:vmodutils:arm-position-saver` switch the arm goes to before every photo, so the camera sees the mat from where it was calibrated. |
| `settle_sec` | number | no | Seconds to wait after reaching `survey_pose` before taking the photo, so the camera's exposure settles. A photo taken straight away comes back overexposed, with pen ink too pale to tell a written tag or card from a fresh one. Default 1; 0 does not wait. |
| `view_camera` | string | no | A `viam:frame-buffer:camera` that each `look` and `find` shows its photo on, with the mat outlined in blue, fresh sheets green, used ones red, near-misses yellow and labelled why, and a dot on each sheet's first corner. Open it in the CONTROL tab. |
| `drawer` | string | for `calibrate` | The drawer that draws the calibration crosses. |
| `tool_orientation` | orientation | **yes** | The pen-down orientation every returned paper carries. |
| `pen_down_z` | number | **yes** | The arm's Z with the pen tip on the mat. |
| `calibration_points` | array | for `calibrate` | At least 5 arm X/Y positions spread across the camera's view, on paper. An uneven layout is fine: the crosses are matched to points by position, not by order. |
| `cross_mm` | number | no | Calibration cross size. Default 10. The detector needs a cross at least 16 px across in the survey photo; from a high survey pose that takes 20–25 mm. |
| `near` | position | no | What "nearest" means when sorting sheets. Default the arm's base. |
| `card_width_mm`, `card_height_mm` | number | no | Default 101.6 x 152.4 (4 x 6 in). |
| `name_tag_width_mm`, `name_tag_height_mm` | number | no | The label's writing area, inside its white backing. Default 82 x 53. |
| `max_size_error_mm` | number | no | How far a sheet's measured size may be from its kind's: within it, size alone decides the kind; outside it for the kind chosen, the sheet is rejected as something else. Default 10. |
| `name_tags` | object | no | Kinds of name tag by name, kept so a stock used before needs no setting up again. See [Name tag profiles](#name-tag-profiles). |
| `active_name_tags` | array | no | The kinds from `name_tags` on the mat now. |

#### Name tag profiles

Name tag stock changes from event to event. Each kind gets a profile, and
`active_name_tags` says which are in use; switching stock is editing that list.

```json
"name_tags": {
  "avery-5144": {
    "border_colour": "blue",
    "label_mm": [85.7, 59.3],
    "writing_area_mm": [66, 38],
    "reads": "landscape"
  }
},
"active_name_tags": ["avery-5144"]
```

A tag of an active kind is found by its printed border before any other check.
The border's outline is the label's, whatever backing is left around it, so a tag
on a large backing and one trimmed flush to the border read the same. Only the
clear area inside the border is checked for writing: the border is print, even
in the pen's colour. A name touching the border would merge with it, so keep the
writing area a few millimetres in from the border.

| Field | Type | Description |
|---|---|---|
| `border_colour` | string | The printed border: `blue`, `red` or `green`. |
| `label_mm` | [number, number] | The label's outside, either way round. A tag measuring more than `max_size_error_mm` off it is rejected. |
| `writing_area_mm` | [number, number] | The clear area the name goes in, as width (along the name) and height, centred in the label. |
| `reads` | string | Which way the name runs: `landscape`, along the label's long side (default), or `portrait`. A border the same both ways has no up; the name goes either way round. |

`find` reports a profile's tags as `name_tag` with `kind_by` `border` and the
`profile` name, and `look` and `view_camera` label them with it.

| Stock | `border_colour` | `label_mm` | `writing_area_mm` |
|---|---|---|---|
| Avery 5144 (blue scalloped border) | `blue` | 85.7 x 59.3 | 66 x 38 |

### `look`

Photographs the mat and reports the sheets it sees, in pixels, without needing
a calibration: the way to check detection on a new mat or under new light.

```json
{"look": {}}
```

With `view_camera` set the picture goes there; without it, the response carries
it as `annotated_png_b64`. `rejected` lists bright shapes that were not taken
for sheets, and why.

### `find`

```json
{"find": {"kind": "name_tag"}}
```

| Option | Type | Description |
|---|---|---|
| `kind` | string | `card` or `name_tag`; omit for both. |
| `include_used` | bool | Also return sheets that already have ink on them. |
| `near` | position | Overrides the configured `near` for this call. |

Returns `sheets`, nearest first, each with `kind`, `kind_by`, `used`, `center`,
`distance_mm`, `measured_mm`, and a `paper` ready for the drawer's `draw`:

```json
{"draw": {"polylines": [...], "paper": <sheet.paper>}}
```

A card counts as used once it has two or more ink strokes 8 mm or longer, so a
stray dot does not waste it. A tag counts as used once it has ink taller than
its printed labels, which is handwriting. A card's top is the short edge nearer
the top of the photo; either way up is fine for a portrait. A tag's paper is
its label, inset from the white backing the camera outlines, and runs the way
the label reads.

Sheets that are found but not usable come back in `rejected` with a reason: a
size that matches neither kind, or corners that a mirrored calibration would
turn into backwards writing. An empty `sheets` is the cue to ask for paper.

### `calibrate`

```json
{"calibrate": {}}
```

Draws the crosses, photographs them and fits the homography. Returns
`crosses_found`, `matched`, `unmatched` points, and the fit's `rms_mm` and
`max_mm`; it refuses a fit from fewer than 5 matched crosses. With
`{"redraw": false}` it refits from crosses already on the mat.

`status` reports whether the finder is calibrated, with the fit's residuals and
when it was made.

`python/find_paper.py` does the image work and runs on its own:

```bash
.venv/bin/python python/find_paper.py sheets < photo.jpg
```

## Credits

The line-drawing model is from
[Learning to Generate Line Drawings that Convey Geometry and Semantics](https://carolineec.github.io/informative_drawings/)
(Chan, Durand, Isola — CVPR 2022), used under the MIT licence.

The sketch style also uses the AnimeGANv2 `face_paint_512_v2` model
([bryandlee/animegan2-pytorch](https://github.com/bryandlee/animegan2-pytorch), MIT) and
MediaPipe's face landmarker and selfie multiclass segmenter
([google-ai-edge/mediapipe](https://github.com/google-ai-edge/mediapipe), Apache 2.0).

## Setting up the capture loop

`capture_and_draw` needs a camera that holds a still, rather than a live stream:
the drawer triggers a shot and then reads it back. Configure a
[frame-buffer](https://github.com/viam-labs/frame-buffer) camera pointed at your
real camera, and a second one to receive previews:

```json
{
  "name": "photo",
  "api": "rdk:component:camera",
  "model": "viam:frame-buffer:camera",
  "attributes": { "camera": "camera-1", "source_name": "color", "delay_sec": 3 }
},
{
  "name": "line-preview",
  "api": "rdk:component:camera",
  "model": "viam:frame-buffer:camera",
  "attributes": {}
}
```

Then point the drawer at them with `"photo": "photo"` and
`"preview_camera": "line-preview"`. Both appear as camera panels in the app —
one shows the photo that was taken, the other the line drawing it became.

The countdown lives on the `photo` camera's `delay_sec`, not on the drawer.

## The application

A read-only dashboard is published alongside the module as a Viam application:
capture feedback, the photo that was taken, the line art generated from it, and
drawing progress. It is deliberately read-only — the arm is triggered by hand
gesture, not by a web page.

It lives in `web/` (Svelte + Vite) and is built into `web/dist`, which ships in
the module tarball; `meta.json` points its `applications` entry at
`web/dist/index.html` and Viam handles hosting and authentication.

The app connects from the browser straight to the machine, using the machine and
credentials Viam supplies when a viewer picks one. So it needs the machine
reachable and the viewer signed in — fine for someone watching a demo on a
laptop, not for an unattended wall display.

```bash
cd web && npm ci && npm run dev   # local development
make web                          # production bundle, as CI and the release build do
```

For local development against a real machine, create `web/.env.local` (gitignored)
with a **machine-scoped** API key — the dashboard reads one machine and an
organization key would be far more authority than the job needs:

```
VITE_MACHINE_HOST=your-machine.abc123.viam.cloud
VITE_API_KEY_ID=...
VITE_API_KEY=...
```

That fallback is behind `import.meta.env.DEV`, so Vite drops it from a
production build and the values are never inlined into one. Credentials Viam
supplies always take precedence.

Each source is polled independently: losing the drawer's status does not blank
the photo and line art, since a drawer too old to know the `status` verb still
draws and its cameras still hold frames.

`vite.config.ts` sets `base: './'`. Viam serves the bundle from a sub-path, so
absolute asset URLs load locally and break once deployed.
