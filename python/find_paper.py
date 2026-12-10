#!/usr/bin/env python3
"""Find the sheets on the drawing mat in a photo from the survey pose, and the
calibration that turns their pixels into arm coordinates.

    find_paper.py sheets  < photo.jpg      sheets on the mat, in pixels
    find_paper.py crosses < photo.jpg      the calibration crosses, in pixels
    find_paper.py fit     < pairs.json     match crosses to the arm points that
                                           drew them; image-to-arm homography

Everything here is in pixels; turning that into millimetres and arm poses is
the Go service's job, with the homography `fit` returns.

A sheet is anything clearly brighter than the mat around it. Whether it is a
portrait card or a name tag is settled by the first of these that can say:

1. Size, when `--sizes` gives the calibration: a tag is much smaller than a
   card, whatever it looks like.
2. The Viam logo printed on a tag. Finding it says tag; not finding it says
   nothing, since a tag design may lack it.
3. Colour: a card is white all over, and a tag a coloured label inside a white
   border (its peel-off backing). Comparing a sheet's middle with its edge
   works whatever the label colour, and cancels the camera's colour cast, but
   misses a white label.
"""

import argparse
import base64
import itertools
import json
import math
import sys
from pathlib import Path

import cv2
import numpy as np

CARD_MM = (101.6, 152.4)
TAG_MM = (85.0, 57.0)
# Mat brightness is fitted as a smooth surface; a sheet must stand this far
# above it. The Cricut grid lines reach about 26, a dim tag border over 30.
BRIGHT_ABOVE_MAT = 29
# A black mat is grey and reads below this lightness (0-255) even under glare,
# which lifts parts of it to 135; sheets read 200 and up.
MAT_DARK_L = 160
MAT_CHROMA = 12
BLACK_MAT_MEDIAN_L = 105
MIN_DARK_MAT_FRACTION = 0.2
BLACK_MAT_SHEET_L = 170
# Smallest sheet, in pixels of area, so grid squares and scraps are ignored.
MIN_SHEET_PX = 8000
MIN_RECT_FILL = 0.9
# Middle-to-edge colour difference (LAB a/b) above which a sheet is a tag.
TAG_COLOUR_SHIFT = 12
# A card is "used" once it has this many ink strokes at least this long.
USED_CARD_STROKES = 2
CARD_STROKE_MM = 8.0
# A tag is "used" once it has handwriting: ink taller than its printed labels.
TAG_HANDWRITING_MM = 4.0
LOGO_MIN_SCORE = 0.45
# Enough to call a sheet a tag on its logo alone. A blank card's best match is
# noise on a flat patch: it scores up to 0.6, with almost no contrast.
LOGO_TAG_SCORE = 0.75
LOGO_TAG_CONTRAST = 10
DEFAULT_LOGO = Path(__file__).resolve().parent.parent / "assets" / "viam_logo.png"


def read_image(data):
    img = cv2.imdecode(np.frombuffer(data, np.uint8), cv2.IMREAD_COLOR)
    if img is None:
        raise SystemExit("could not decode the image on stdin")
    return img


def mat_region(lab):
    """The mat: a black one if most of the view is dark, else the big region
    that isn't the reddish wooden table around a green one."""
    # Grey, not too bright: a black mat even where glare lifts it, but not the
    # yellowish wood around it or the white sheets on it.
    neutral = (np.abs(lab[..., 1] - 128) < MAT_CHROMA) & (np.abs(lab[..., 2] - 128) < MAT_CHROMA)
    dark = (neutral & (lab[..., 0] < MAT_DARK_L)).astype(np.uint8) * 255
    dark = cv2.morphologyEx(dark, cv2.MORPH_OPEN, np.ones((15, 15), np.uint8))
    contours, _ = cv2.findContours(dark, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_SIMPLE)
    biggest = max(contours, key=cv2.contourArea) if contours else None
    black = biggest is not None and cv2.contourArea(biggest) >= MIN_DARK_MAT_FRACTION * dark.size
    if black:
        region = np.zeros(dark.shape, np.uint8)
        cv2.drawContours(region, [biggest], -1, 255, -1)
        # A pale grey-green cutting mat is grey enough to pass too; black reads darker.
        black = np.median(lab[..., 0][(region > 0) & (dark > 0)]) < BLACK_MAT_MEDIAN_L
    if not black:
        mat = (lab[..., 1] < 134).astype(np.uint8) * 255
        mat = cv2.morphologyEx(mat, cv2.MORPH_OPEN, np.ones((15, 15), np.uint8))
        contours, _ = cv2.findContours(mat, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_SIMPLE)
        if not contours:
            return None, None, False
        biggest = max(contours, key=cv2.contourArea)
    hull = cv2.convexHull(biggest)
    inside = np.zeros(lab.shape[:2], np.uint8)
    cv2.drawContours(inside, [hull], -1, 255, -1)
    return hull, cv2.erode(inside, np.ones((9, 9), np.uint8)), black


def mat_background(lightness, inside):
    """A quadratic fit of the mat's brightness, ignoring anything brighter.

    Lighting varies across the mat, so a fixed threshold either misses dim
    sheets or catches bright mat.
    """
    h, w = lightness.shape
    ys, xs = np.nonzero(inside)
    pick = np.random.default_rng(0).choice(len(xs), min(20000, len(xs)), replace=False)
    xs, ys = xs[pick], ys[pick]

    def basis(x, y):
        x, y = x / w, y / h
        return np.stack([np.ones_like(x), x, y, x * x, x * y, y * y], -1)

    b = basis(xs.astype(float), ys.astype(float))
    vals = lightness[ys, xs]
    keep = np.ones(len(xs), bool)
    for _ in range(5):
        coef, *_ = np.linalg.lstsq(b[keep], vals[keep], rcond=None)
        keep = (vals - (b * coef).sum(-1)) < 8
    gx, gy = np.meshgrid(np.arange(w, dtype=float), np.arange(h, dtype=float))
    return (basis(gx, gy) * coef).sum(-1)


def quad_corners(contour):
    """Four sub-pixel corners, clockwise in the image, from straight-line fits
    to each side. Perspective makes a sheet a general quadrilateral, so a
    rotated rectangle would misplace its corners."""
    peri = cv2.arcLength(contour, True)
    approx = cv2.approxPolyDP(contour, 0.02 * peri, True).reshape(-1, 2)
    if len(approx) != 4:
        return order_clockwise(cv2.boxPoints(cv2.minAreaRect(contour)))
    approx = order_clockwise(approx.astype(float))
    pts = contour.reshape(-1, 2).astype(float)
    lines = []
    for i in range(4):
        a, b = approx[i], approx[(i + 1) % 4]
        d = b - a
        length = np.linalg.norm(d)
        rel = pts - a
        t = (rel[:, 0] * d[0] + rel[:, 1] * d[1]) / (length * length)
        dist = np.abs(d[0] * rel[:, 1] - d[1] * rel[:, 0]) / length
        side = pts[(t > 0.15) & (t < 0.85) & (dist < 4)]
        if len(side) < 5:
            return approx
        vx, vy, x0, y0 = cv2.fitLine(side.astype(np.float32), cv2.DIST_HUBER, 0, 0.01, 0.01).ravel()
        lines.append((np.array([x0, y0]), np.array([vx, vy])))
    corners = []
    for i in range(4):
        (p1, d1), (p2, d2) = lines[i - 1], lines[i]
        m = np.array([d1, -d2]).T
        if abs(np.linalg.det(m)) < 1e-6:
            return approx
        s, _ = np.linalg.solve(m, p2 - p1)
        corners.append(p1 + s * d1)
    return np.array(corners)


def order_clockwise(pts):
    """Clockwise on screen (y runs down), starting top-left-most."""
    pts = np.asarray(pts, float)
    c = pts.mean(0)
    pts = pts[np.argsort(np.arctan2(pts[:, 1] - c[1], pts[:, 0] - c[0]))]
    start = np.argmin(pts.sum(1))
    return np.roll(pts, -start, axis=0)


def side_lengths(corners):
    return [float(np.linalg.norm(corners[(i + 1) % 4] - corners[i])) for i in range(4)]


def start_at(corners, first):
    return np.roll(corners, -first, axis=0)


def portrait_order(corners):
    """A card's corners from its top-left with a short edge across the top:
    portrait. Either way up is fine, so the top is the short edge nearer the
    top of the image."""
    sides = side_lengths(corners)
    short = [i for i in range(4) if sides[i] <= sides[(i + 1) % 4]]
    first = min(short, key=lambda i: corners[i][1] + corners[(i + 1) % 4][1])
    return start_at(corners, first)


def reading_order(corners, up):
    """Corners from the top-left as the label reads, given its "up" in the image."""
    right = np.array([-up[1], up[0]])
    c = corners.mean(0)
    rel = corners - c
    first = int(np.argmax(rel[:, 0] * (up[0] - right[0]) + rel[:, 1] * (up[1] - right[1])))
    return start_at(corners, first)


# The logo template turned by each angle (clockwise on screen) and where the
# label's "up" then points in the image.
ROTATIONS = {
    0: (None, (0.0, -1.0)),
    90: (cv2.ROTATE_90_CLOCKWISE, (1.0, 0.0)),
    180: (cv2.ROTATE_180, (0.0, 1.0)),
    270: (cv2.ROTATE_90_COUNTERCLOCKWISE, (-1.0, 0.0)),
}


def find_logo(gray, mask, template):
    """Best match of the logo inside mask over four turns and a range of sizes,
    since the logo's place and size vary between tag designs."""
    ys, xs = np.nonzero(mask)
    if len(xs) == 0:
        return None
    x0, x1, y0, y1 = xs.min(), xs.max() + 1, ys.min(), ys.max() + 1
    region = gray[y0:y1, x0:x1]
    best = None
    for deg, (code, up) in ROTATIONS.items():
        turned = template if code is None else cv2.rotate(template, code)
        for scale in np.linspace(0.6, 1.8, 13):
            t = cv2.resize(turned, None, fx=scale, fy=scale, interpolation=cv2.INTER_AREA)
            if t.shape[0] >= region.shape[0] or t.shape[1] >= region.shape[1] or min(t.shape) < 8:
                continue
            res = cv2.matchTemplate(region, t, cv2.TM_CCOEFF_NORMED)
            _, score, _, at = cv2.minMaxLoc(res)
            if best is None or score > best["score"]:
                patch = region[at[1]:at[1] + t.shape[0], at[0]:at[0] + t.shape[1]]
                best = {"rotation": deg, "score": float(score), "up": up, "contrast": float(patch.std()),
                        "box": [int(x0 + at[0]), int(y0 + at[1]), int(t.shape[1]), int(t.shape[0])]}
    return best


def is_tag_logo(logo):
    return logo is not None and logo["score"] >= LOGO_TAG_SCORE and logo["contrast"] >= LOGO_TAG_CONTRAST


def measured_mm(corners, homography):
    """The sheet's short and long side in mm, each the mean of a pair of opposite sides."""
    mm = cv2.perspectiveTransform(corners.reshape(-1, 1, 2).astype(float), np.asarray(homography, float))
    sides = side_lengths(mm.reshape(-1, 2))
    a, b = (sides[0] + sides[2]) / 2, (sides[1] + sides[3]) / 2
    return min(a, b), max(a, b)


def kind_by_size(measured, sizes):
    """The one kind the sheet measures as, within the tolerance, or None."""
    fits = [kind for kind, key in (("card", "card_mm"), ("name_tag", "name_tag_mm"))
            if all(abs(m - n) <= sizes["max_error_mm"] for m, n in zip(measured, sorted(sizes[key])))]
    return fits[0] if len(fits) == 1 else None


def find_logo_square(gray, mask, template, corners):
    """find_logo on the tag turned square to the image first: the template
    matches only at whole quarter turns, and a tag lying at an angle between
    them scored too low to be read the right way up."""
    edge = corners[1] - corners[0]
    deg = math.degrees(math.atan2(edge[1], edge[0]))
    deg = (deg + 45) % 90 - 45
    centre = tuple(float(v) for v in corners.mean(0))
    turn = cv2.getRotationMatrix2D(centre, deg, 1.0)
    h, w = gray.shape
    logo = find_logo(cv2.warpAffine(gray, turn, (w, h), flags=cv2.INTER_LINEAR, borderValue=0),
                     cv2.warpAffine(mask, turn, (w, h), flags=cv2.INTER_NEAREST), template)
    if logo is None:
        return None
    back = cv2.invertAffineTransform(turn)
    x, y, bw, bh = logo["box"]
    box = np.array([[x, y], [x + bw, y], [x + bw, y + bh], [x, y + bh]], float)
    box = box @ back[:, :2].T + back[:, 2]
    bx, by = box.min(0)
    ex, ey = box.max(0)
    logo["box"] = [int(bx), int(by), int(math.ceil(ex - bx)), int(math.ceil(ey - by))]
    logo["up"] = tuple(float(v) for v in back[:, :2] @ np.array(logo["up"]))
    logo["rotation"] = int(round((logo["rotation"] - deg) % 360))
    return logo


def ink_strokes(lightness, mask, px_per_mm, exclude=None):
    """Dark marks inside mask: (long side, short side) in mm for each one."""
    if not mask.any():
        return []
    paper = np.median(lightness[mask > 0])
    dark = ((lightness < paper * 0.7) & (mask > 0)).astype(np.uint8) * 255
    if exclude is not None:
        x, y, w, h = exclude
        pad = int(2 * px_per_mm)
        dark[max(0, y - pad):y + h + pad, max(0, x - pad):x + w + pad] = 0
    dark = cv2.morphologyEx(dark, cv2.MORPH_CLOSE, np.ones((3, 3), np.uint8))
    n, labels, stats, _ = cv2.connectedComponentsWithStats(dark)
    out = []
    for i in range(1, n):
        if stats[i, cv2.CC_STAT_AREA] < 4:
            continue
        pts = np.column_stack(np.nonzero(labels == i)[::-1]).astype(np.float32)
        (_, _), (a, b), _ = cv2.minAreaRect(pts)
        out.append((max(a, b) / px_per_mm, min(a, b) / px_per_mm))
    return out


# A printed border's colour, as a test on LAB (OpenCV's 0-255 scale): blue
# reads b well below 128, red a well above, green a well below.
BORDER_COLOURS = {
    "blue": lambda lab: lab[..., 2] < 112,
    "red": lambda lab: lab[..., 1] > 150,
    "green": lambda lab: lab[..., 1] < 108,
}
MIN_BORDER_FILL = 0.85
MAX_BORDER_ASPECT_ERROR = 0.2


def find_bordered_tags(img, lab, inside, profiles, sizes=None):
    """Name tags known by a printed border: the border's outline is the label's,
    whatever backing is left around it, and only inside it can there be writing.
    Each profile is {"name", "border_colour", "label_mm": [a, b], "reads":
    "landscape" | "portrait"}."""
    lightness = lab[..., 0]
    tags, covered = [], np.zeros(lightness.shape, np.uint8)
    for prof in profiles:
        test = BORDER_COLOURS.get(prof.get("border_colour"))
        if test is None:
            continue
        short_mm, long_mm = sorted(prof["label_mm"])
        ink = (test(lab) & (lightness > 50) & (lightness < 230) & (inside > 0)).astype(np.uint8) * 255
        ink = cv2.morphologyEx(ink, cv2.MORPH_CLOSE, np.ones((5, 5), np.uint8))
        _, parts = cv2.connectedComponents(ink)
        contours, _ = cv2.findContours(ink, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_NONE)
        for c in contours:
            area = cv2.contourArea(c)
            if area < MIN_SHEET_PX / 2:
                continue
            (_, _), (rw, rh), _ = cv2.minAreaRect(c)
            if area / (rw * rh) < MIN_BORDER_FILL:
                continue
            if abs(max(rw, rh) / min(rw, rh) - long_mm / short_mm) > MAX_BORDER_ASPECT_ERROR:
                continue
            corners = quad_corners(c)
            measured = measured_mm(corners, sizes["homography"]) if sizes else None
            if measured and not all(abs(m - n) <= sizes["max_error_mm"] for m, n in zip(measured, (short_mm, long_mm))):
                continue
            label = np.zeros(lightness.shape, np.uint8)
            cv2.drawContours(label, [c], -1, 255, -1)
            ppm = (max(rw, rh) / long_mm + min(rw, rh) / short_mm) / 2
            # Writing can only be on the white inside the border: the border
            # itself, in the pen's own colour as often as not, is print. It is the
            # one piece of that colour reaching the outline; a name in the same
            # blue is a piece of its own.
            x, y = c[0, 0]
            ring = cv2.dilate((parts == parts[y, x]).astype(np.uint8) * 255, np.ones((7, 7), np.uint8))
            field = cv2.erode(cv2.bitwise_and(label, cv2.bitwise_not(ring)), np.ones((int(1.5 * ppm) | 1,) * 2, np.uint8))
            paper = np.median(lightness[field > 0]) if field.any() else 255
            marks = (((lightness < paper * 0.7) | test(lab)) & (field > 0)).astype(np.uint8) * 255
            n, _, stats, _ = cv2.connectedComponentsWithStats(cv2.morphologyEx(marks, cv2.MORPH_CLOSE, np.ones((3, 3), np.uint8)))
            tall = [i for i in range(1, n) if stats[i, cv2.CC_STAT_AREA] >= 4
                    and max(stats[i, cv2.CC_STAT_WIDTH], stats[i, cv2.CC_STAT_HEIGHT]) / ppm >= TAG_HANDWRITING_MM]
            portrait = portrait_order(corners)
            corners = portrait if prof.get("reads") == "portrait" else start_at(portrait, 1)
            sheet = {"kind": "name_tag", "kind_by": "border", "profile": prof["name"],
                     "size_px": [round(min(rw, rh), 1), round(max(rw, rh), 1)],
                     "handwriting": len(tall), "used": len(tall) > 0, "logo": None,
                     "corners_px": [[round(float(x), 2), round(float(y), 2)] for x, y in corners]}
            if measured:
                sheet["measured_mm"] = [round(measured[0], 1), round(measured[1], 1)]
            tags.append(sheet)
            covered |= label
    return tags, covered


def find_sheets(img, template, sizes=None, profiles=None):
    """sizes, when given, is the calibration and the outlines to tell kinds
    apart by: {"homography": image-to-mm 3x3, "card_mm": [w, h],
    "name_tag_mm": [w, h], "max_error_mm": tolerance}. profiles, when given,
    are name tags known by a printed border (see find_bordered_tags); they are
    found first, and whatever the camera outlines around one, its backing or
    its own white middle, is that tag."""
    lab = cv2.cvtColor(img, cv2.COLOR_BGR2LAB).astype(float)
    lightness = lab[..., 0]
    gray = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY)
    hull, inside, black = mat_region(lab)
    if hull is None:
        return {"sheets": [], "rejected": [], "mat_px": []}
    if black:
        # Glare lifts parts of a black mat to 80 or more, sharper than a smooth
        # fit follows, but a sheet's border stays far above it.
        # A tag's label can be no brighter than glare on the mat, but the mat is
        # grey and a label is coloured.
        chroma = np.hypot(lab[..., 1] - 128, lab[..., 2] - 128)
        above = (lightness > BLACK_MAT_SHEET_L) | ((lightness > 100) & (chroma >= MAT_CHROMA))
    else:
        above = (lightness - mat_background(lightness, inside)) > BRIGHT_ABOVE_MAT
    bright = (above & (inside > 0)).astype(np.uint8) * 255
    bright = cv2.morphologyEx(bright, cv2.MORPH_CLOSE, np.ones((3, 3), np.uint8))
    # Fill each outline (a tag's label is darker than its border), then open with
    # a big kernel: solid sheets survive, thin lines touching them don't.
    contours, _ = cv2.findContours(bright, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_SIMPLE)
    solid = np.zeros_like(bright)
    cv2.drawContours(solid, contours, -1, 255, -1)
    solid = cv2.morphologyEx(solid, cv2.MORPH_OPEN, np.ones((21, 21), np.uint8))
    # Every boundary pixel is kept: the corner fit needs points along each side.
    contours, _ = cv2.findContours(solid, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_NONE)

    sheets, rejected = [], []
    covered = np.zeros(lightness.shape, np.uint8)
    if profiles:
        sheets, covered = find_bordered_tags(img, lab, inside, profiles, sizes)

    def reject(c, reason):
        if cv2.contourArea(c) >= MIN_SHEET_PX / 4:
            rejected.append({"reason": reason, "outline_px": cv2.approxPolyDP(c, 2, True).reshape(-1, 2).tolist()})

    for c in contours:
        area = cv2.contourArea(c)
        m = cv2.moments(c)
        if m["m00"] and covered[int(m["m01"] / m["m00"]), int(m["m10"] / m["m00"])]:
            continue
        if area < MIN_SHEET_PX:
            reject(c, "too small")
            continue
        (_, _), (rw, rh), _ = cv2.minAreaRect(c)
        if area / (rw * rh) < MIN_RECT_FILL:
            reject(c, "not rectangular")
            continue
        filled = np.zeros(solid.shape, np.uint8)
        cv2.drawContours(filled, [c], -1, 255, -1)
        core = cv2.erode(filled, np.ones((31, 31), np.uint8))
        edge = filled & ~cv2.erode(filled, np.ones((7, 7), np.uint8))
        if not core.any() or not edge.any():
            continue
        ab = lab[..., 1:]
        shift = float(np.linalg.norm(np.median(ab[core > 0], 0) - np.median(ab[edge > 0], 0)))
        corners = quad_corners(c)
        long_px, short_px = max(rw, rh), min(rw, rh)
        measured = measured_mm(corners, sizes["homography"]) if sizes else None

        def px_per_mm(nominal):
            short_mm, long_mm = measured or (min(nominal), max(nominal))
            return (long_px / long_mm + short_px / short_mm) / 2

        def interior(ppm):
            # Keep ink checks off the sheet's edge, where the border meets the mat.
            return cv2.erode(filled, np.ones((int(3 * ppm) | 1,) * 2, np.uint8))

        kind = kind_by_size(measured, sizes) if sizes else None
        kind_by = "size"
        logo = None
        if kind != "card":
            tag_interior = interior(px_per_mm(TAG_MM))
            logo = find_logo_square(gray, tag_interior, template, corners)
            if kind is None and is_tag_logo(logo):
                kind, kind_by = "name_tag", "logo"
        if kind is None:
            kind = "name_tag" if shift >= TAG_COLOUR_SHIFT else "card"
            kind_by = "colour"
        sheet = {"kind": kind, "kind_by": kind_by, "colour_shift": round(shift, 1),
                 "size_px": [round(short_px, 1), round(long_px, 1)]}
        if measured:
            sheet["measured_mm"] = [round(measured[0], 1), round(measured[1], 1)]
        if kind == "name_tag":
            ppm = px_per_mm(TAG_MM)
            if logo and logo["score"] >= LOGO_MIN_SCORE:
                corners = reading_order(corners, np.array(logo["up"]))
                sheet["logo"] = {"rotation": logo["rotation"], "score": round(logo["score"], 2),
                                 "contrast": round(logo["contrast"], 1), "box_px": logo["box"]}
                exclude = logo["box"]
            else:
                # Without the logo, which way up is unknown; keep it landscape.
                corners = start_at(portrait_order(corners), 1)
                sheet["logo"] = None
                exclude = None
            marks = ink_strokes(lightness, tag_interior, ppm, exclude)
            tall = [m for m in marks if m[1] >= TAG_HANDWRITING_MM]
            sheet["handwriting"] = len(tall)
            sheet["used"] = len(tall) > 0
        else:
            corners = portrait_order(corners)
            ppm = px_per_mm(CARD_MM)
            marks = ink_strokes(lightness, interior(ppm), ppm)
            strokes = [m for m in marks if m[0] >= CARD_STROKE_MM]
            sheet["strokes"] = len(strokes)
            sheet["used"] = len(strokes) >= USED_CARD_STROKES
        sheet["corners_px"] = [[round(float(x), 2), round(float(y), 2)] for x, y in corners]
        sheets.append(sheet)
    return {"sheets": sheets, "rejected": rejected, "mat_px": hull.reshape(-1, 2).tolist()}


def annotate(img, found):
    """The photo with what was found drawn on it: the mat in blue, fresh sheets
    green, used ones red, near-misses yellow, and a dot on each sheet's first
    corner (the top left the drawer writes from)."""
    out = img.copy()
    font, scale, thick = cv2.FONT_HERSHEY_SIMPLEX, 0.6, 2
    if found.get("mat_px"):
        cv2.polylines(out, [np.array(found["mat_px"], np.int32)], True, (255, 128, 0), 2)
    for r in found.get("rejected", []):
        pts = np.array(r["outline_px"], np.int32)
        cv2.polylines(out, [pts], True, (0, 220, 255), 2)
        x, y = pts.min(0)
        cv2.putText(out, r["reason"], (int(x), int(y) - 6), font, scale, (0, 220, 255), thick)
    for s in found.get("sheets", []):
        pts = np.array(s["corners_px"], np.int32)
        colour = (0, 0, 255) if s.get("used") else (0, 200, 0)
        cv2.polylines(out, [pts], True, colour, 3)
        cv2.circle(out, tuple(int(v) for v in pts[0]), 7, colour, -1)
        if s["kind"] == "name_tag":
            logo = s.get("logo")
            detail = s["profile"] if s.get("profile") else (f"logo {logo['score']}" if logo else "no logo")
            label = f"name tag by {s['kind_by']}, {'used' if s.get('used') else 'fresh'}, {detail}"
        else:
            label = f"card by {s['kind_by']}, {'used' if s.get('used') else 'fresh'}, {s.get('strokes', 0)} strokes"
        cx, cy = pts.mean(0).astype(int)
        (w, h), _ = cv2.getTextSize(label, font, scale, thick)
        org = (int(cx - w / 2), int(cy + h / 2))
        cv2.putText(out, label, org, font, scale, (0, 0, 0), thick + 3)
        cv2.putText(out, label, org, font, scale, colour, thick)
    ok, png = cv2.imencode(".png", out)
    if not ok:
        raise SystemExit("could not encode the annotated image")
    return base64.b64encode(png.tobytes()).decode()


def find_crosses(img, min_px=8, max_px=80):
    """Centres of drawn calibration crosses: thin dark marks about as wide as
    they are tall that fill little of their bounding box."""
    gray = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY)
    local = cv2.medianBlur(gray, 31).astype(float)
    dark = ((gray.astype(float) < local * 0.65) & (local > 120)).astype(np.uint8) * 255
    dark = cv2.morphologyEx(dark, cv2.MORPH_CLOSE, np.ones((3, 3), np.uint8))
    n, labels, stats, centroids = cv2.connectedComponentsWithStats(dark)
    out = []
    for i in range(1, n):
        x, y, w, h, area = stats[i]
        if not (min_px <= w <= max_px and min_px <= h <= max_px):
            continue
        if not 0.6 <= w / h <= 1.6 or area / (w * h) > 0.5:
            continue
        # A plus sign's arms run through its middle row and column; a band, as a
        # fine-tipped pen's 1-2 px lines rarely fall on the exact middle pixel.
        band = max(2, min(w, h) // 8)
        rows = labels[y + h // 2 - band:y + h // 2 + band + 1, x:x + w] == i
        cols = labels[y:y + h, x + w // 2 - band:x + w // 2 + band + 1] == i
        mid_row, mid_col = rows.any(0), cols.any(1)
        # Most of both: where cards meet, their dark gaps make L and T shapes
        # that run only half of one.
        if mid_row.mean() < 0.75 or mid_col.mean() < 0.75:
            continue
        out.append([round(float(centroids[i][0]), 2), round(float(centroids[i][1]), 2)])
    return out


def fit_homography(image_points, arm_points, tol_px=6.0):
    """Match each arm point to the cross it drew and fit image -> arm.

    Which cross is which isn't known, so assignments of four well-spread arm
    points to four detected crosses are tried, and the one that explains the
    most other crosses wins. More than one set of four is tried, since a cross
    that came out too faint to find leaves its point nothing to match. A camera
    looking down sees the mat mirrored relative to the arm's frame, so a match
    that isn't mirrored is refused: a symmetric layout fits its own mirror
    image just as well.
    """
    img = np.asarray(image_points, float)
    arm = np.asarray(arm_points, float)
    if len(arm) < 4 or len(img) < 4:
        raise SystemExit("need at least four crosses and four arm points")

    def signed_area(q):
        x, y = q[:, 0], q[:, 1]
        return 0.5 * float(np.dot(x, np.roll(y, -1)) - np.dot(y, np.roll(x, -1)))

    def hull_area(q):
        return cv2.contourArea(cv2.convexHull(arm[list(q)].astype(np.float32)))

    quads = sorted(itertools.combinations(range(len(arm)), 4), key=hull_area, reverse=True)
    quads = [q for q in quads if hull_area(q) >= 0.25 * hull_area(quads[0])][:12]
    best = None
    for anchors in quads:
        src = arm[list(anchors)].astype(np.float32)
        # Order the anchors around their hull so their signed area means something.
        centre = src.mean(0)
        order = np.argsort(np.arctan2(src[:, 1] - centre[1], src[:, 0] - centre[0]))
        anchors = [anchors[k] for k in order]
        src = src[order]
        for perm in itertools.permutations(range(len(img)), 4):
            dst = img[list(perm)].astype(np.float32)
            if signed_area(src) * signed_area(dst) >= 0:
                continue
            try:
                h = cv2.getPerspectiveTransform(src, dst)
            except cv2.error:
                continue
            projected = cv2.perspectiveTransform(arm.reshape(-1, 1, 2), h).reshape(-1, 2)
            if not np.all(np.isfinite(projected)):
                continue
            d = np.linalg.norm(projected[:, None, :] - img[None, :, :], axis=2)
            match = d.argmin(1)
            ok = d[np.arange(len(arm)), match] < tol_px
            # One cross per arm point.
            if len(set(match[ok])) != ok.sum():
                continue
            score = (ok.sum(), -d[np.arange(len(arm)), match][ok].sum())
            if best is None or score > best[0]:
                best = (score, match, ok)
    if best is None or best[0][0] < 4:
        raise SystemExit("could not match the crosses to the arm points")
    _, match, ok = best
    pairs_img = img[match[ok]]
    pairs_arm = arm[ok]
    h, _ = cv2.findHomography(pairs_img, pairs_arm, 0)
    mapped = cv2.perspectiveTransform(pairs_img.reshape(-1, 1, 2), h).reshape(-1, 2)
    residual = np.linalg.norm(mapped - pairs_arm, axis=1)
    return {
        "homography": h.tolist(),
        "matched": [{"arm": a.tolist(), "image": i.tolist(), "residual_mm": round(float(r), 3)}
                    for a, i, r in zip(pairs_arm, pairs_img, residual)],
        "unmatched_arm_points": arm[~ok].tolist(),
        "rms_mm": round(float(math.sqrt(np.mean(residual ** 2))), 3),
        "max_mm": round(float(residual.max()), 3),
    }


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("sheets")
    s.add_argument("--logo", default=str(DEFAULT_LOGO))
    s.add_argument("--annotate", action="store_true", help="add the photo with what was found drawn on it")
    s.add_argument("--profiles", type=json.loads,
                   help='name tags known by a printed border: [{"name", "border_colour", "label_mm", "reads"}]')
    s.add_argument("--sizes", type=json.loads,
                   help='tell kinds apart by size first: {"homography", "card_mm", "name_tag_mm", "max_error_mm"}')
    c = sub.add_parser("crosses")
    c.add_argument("--min-px", type=int, default=8)
    c.add_argument("--max-px", type=int, default=80)
    sub.add_parser("fit")
    a = p.parse_args()

    data = sys.stdin.buffer.read()
    if a.cmd == "sheets":
        template = cv2.imread(a.logo, cv2.IMREAD_GRAYSCALE)
        if template is None:
            raise SystemExit(f"could not read the logo template {a.logo}")
        img = read_image(data)
        out = find_sheets(img, template, a.sizes, a.profiles)
        if a.annotate:
            out["annotated_png_b64"] = annotate(img, out)
    elif a.cmd == "crosses":
        out = {"crosses": find_crosses(read_image(data), a.min_px, a.max_px)}
    else:
        req = json.loads(data)
        out = fit_homography(req["image_points"], req["arm_points"])
    json.dump(out, sys.stdout)


if __name__ == "__main__":
    main()
