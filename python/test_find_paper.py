import json
import subprocess
import sys
from pathlib import Path

import cv2
import numpy as np
import pytest

from find_paper import DEFAULT_LOGO, find_crosses, find_sheets, fit_homography

HERE = Path(__file__).resolve().parent
MAT = cv2.imread(str(HERE / "testdata" / "mat_view.jpg"))
LOGO = cv2.imread(str(DEFAULT_LOGO), cv2.IMREAD_GRAYSCALE)


def sheets_of(img):
    found = find_sheets(img, LOGO)["sheets"]
    return {s["kind"]: s for s in found}, found


def test_finds_the_card_and_the_tag_on_the_mat_only():
    by_kind, found = sheets_of(MAT)
    # The tag and the drawn portrait off the mat, bottom left, are not counted.
    assert sorted(s["kind"] for s in found) == ["card", "name_tag"]
    assert not by_kind["card"]["used"]
    assert not by_kind["name_tag"]["used"]


def test_a_single_dot_does_not_use_up_a_card():
    by_kind, _ = sheets_of(MAT)
    assert by_kind["card"]["strokes"] < 2


def test_card_corners_run_clockwise_from_a_short_top_edge():
    by_kind, _ = sheets_of(MAT)
    c = np.array(by_kind["card"]["corners_px"])
    top, right = np.linalg.norm(c[1] - c[0]), np.linalg.norm(c[2] - c[1])
    assert top < right
    assert top / right == pytest.approx(101.6 / 152.4, abs=0.05)
    # Clockwise on screen: the second corner is to the right of the first.
    assert c[1][0] > c[0][0]


def test_tag_reads_from_its_logo():
    by_kind, _ = sheets_of(MAT)
    tag = by_kind["name_tag"]
    assert abs(tag["logo"]["rotation"] - 180) <= 5
    # Upside down in the image, so its top-left is the image's bottom-right.
    tl = np.array(tag["corners_px"][0])
    centre = np.mean(tag["corners_px"], 0)
    assert tl[0] > centre[0] and tl[1] > centre[1]


def test_turning_the_photo_turns_the_tag_reading():
    turned = cv2.rotate(MAT, cv2.ROTATE_90_CLOCKWISE)
    by_kind, _ = sheets_of(turned)
    tag = by_kind["name_tag"]
    assert abs(tag["logo"]["rotation"] - 270) <= 5
    tl = np.array(tag["corners_px"][0])
    centre = np.mean(tag["corners_px"], 0)
    # The original top-left (image bottom-right) turns to the bottom-left.
    assert tl[0] < centre[0] and tl[1] > centre[1]


def test_lines_on_a_card_use_it_up():
    img = MAT.copy()
    for y in (300, 340, 380):
        cv2.line(img, (840, y), (970, y + 20), (30, 30, 30), 3)
    by_kind, _ = sheets_of(img)
    assert by_kind["card"]["strokes"] >= 3
    assert by_kind["card"]["used"]


def test_a_written_name_uses_up_a_tag_but_its_printed_labels_do_not():
    img = MAT.copy()
    # Upside down in the image, like the tag.
    patch = np.full((40, 130, 3), 255, np.uint8)
    cv2.putText(patch, "Ada", (5, 32), cv2.FONT_HERSHEY_SIMPLEX, 1.2, (0, 0, 0), 3)
    patch = cv2.rotate(patch, cv2.ROTATE_180)
    region = img[450:490, 490:620]
    img[450:490, 490:620] = np.where(patch < 128, patch, region)
    by_kind, _ = sheets_of(img)
    assert by_kind["name_tag"]["used"]


def synthetic_crosses(arm_points, h_arm_to_img, size=(720, 1280), arm_mm=10):
    img = np.full((*size, 3), 235, np.uint8)
    arms = np.asarray(arm_points, float)
    for x, y in arms:
        ends = np.array([[x - arm_mm / 2, y], [x + arm_mm / 2, y], [x, y - arm_mm / 2], [x, y + arm_mm / 2]])
        e = cv2.perspectiveTransform(ends.reshape(-1, 1, 2), h_arm_to_img).reshape(-1, 2)
        cv2.line(img, tuple(np.round(e[0]).astype(int)), tuple(np.round(e[1]).astype(int)), (20, 20, 20), 2)
        cv2.line(img, tuple(np.round(e[2]).astype(int)), tuple(np.round(e[3]).astype(int)), (20, 20, 20), 2)
    return img


ARM = [[150, -250], [150, 0], [150, 250], [300, -250], [300, 0], [300, 250], [230, -120]]
# Arm X runs up the image and arm Y to the left, with a little perspective.
H_ARM_TO_IMG = np.array([[0.0, -2.0, 640.0], [-2.0, 0.0, 950.0], [0.0, 0.0002, 1.0]])


def test_finds_drawn_crosses():
    img = synthetic_crosses(ARM, H_ARM_TO_IMG)
    found = np.array(find_crosses(img))
    want = cv2.perspectiveTransform(np.array(ARM, float).reshape(-1, 1, 2), H_ARM_TO_IMG).reshape(-1, 2)
    assert len(found) == len(ARM)
    for w in want:
        assert np.min(np.linalg.norm(found - w, axis=1)) < 1.0


def test_fit_recovers_arm_positions_whatever_order_the_crosses_come_in():
    img = synthetic_crosses(ARM, H_ARM_TO_IMG)
    found = find_crosses(img)[::-1]
    out = fit_homography(found, ARM)
    assert len(out["matched"]) == len(ARM)
    assert out["max_mm"] < 0.6
    h = np.array(out["homography"])
    probe = cv2.perspectiveTransform(np.array([[[640.0, 500.0]]]), h).ravel()
    want = cv2.perspectiveTransform(np.array([[[640.0, 500.0]]]), np.linalg.inv(H_ARM_TO_IMG)).ravel()
    assert np.linalg.norm(probe - want) < 0.6


def test_fit_ignores_a_stray_mark_and_reports_a_missing_cross():
    img = synthetic_crosses(ARM[:-1], H_ARM_TO_IMG)
    found = find_crosses(img) + [[100.0, 100.0]]
    out = fit_homography(found, ARM)
    assert len(out["matched"]) == len(ARM) - 1
    assert out["unmatched_arm_points"] == [ARM[-1]]


def test_cli_sheets_round_trip():
    raw = (HERE / "testdata" / "mat_view.jpg").read_bytes()
    out = subprocess.run([sys.executable, str(HERE / "find_paper.py"), "sheets"], input=raw,
                         capture_output=True, check=True)
    assert len(json.loads(out.stdout)["sheets"]) == 2



def test_a_black_mat_with_tilted_tags():
    found = find_sheets(cv2.imread(str(HERE / "testdata" / "black_mat.jpg")),
                        cv2.imread(str(DEFAULT_LOGO), cv2.IMREAD_GRAYSCALE))["sheets"]
    tags = [s for s in found if s["kind"] == "name_tag"]
    cards = [s for s in found if s["kind"] == "card"]
    assert len(tags) == 8
    assert all(t["logo"] and t["logo"]["score"] > 0.6 for t in tags)
    # The fifth card has a corner hidden under the arm's shadow.
    assert len(cards) == 4
    assert not any(s["used"] for s in found)


def test_crosses_on_cards_on_a_black_mat():
    found = find_crosses(cv2.imread(str(HERE / "testdata" / "crosses_black_mat.jpg")))
    # Eight drawn; one has a faint arm. The L and T shapes where cards meet are not crosses.
    assert len(found) == 7
    assert all(400 < x < 1100 or 300 < x < 400 for x, _ in found)


def test_fit_refuses_the_mirror_image_of_a_symmetric_layout():
    # A 3-2-3 layout with its far corner's cross missing fits its own mirror
    # image to a fraction of a millimetre; only the unmirrored match is right.
    image = [[1006.29, 214.02], [689.73, 224.38], [371.83, 228.53], [544.07, 328.39],
             [860.36, 331.97], [694.26, 444.96], [361.87, 458.24]]
    arm = [[387, 199], [388, 0], [392, -200], [322, 92], [319, -109], [241, 209], [246, -2], [242, -208]]
    out = fit_homography(image, arm)
    pairs = {tuple(m["arm"]): m["image"] for m in out["matched"]}
    assert pairs[(387.0, 199.0)] == [371.83, 228.53]
    assert out["unmatched_arm_points"] == [[242.0, -208.0]]


def test_a_black_mat_under_glare():
    # Glare lifts half the mat to the brightness of a tag's label.
    found = find_sheets(cv2.imread(str(HERE / "testdata" / "black_mat_glare.jpg")),
                        cv2.imread(str(DEFAULT_LOGO), cv2.IMREAD_GRAYSCALE))["sheets"]
    assert sorted(s["kind"] for s in found) == ["card", "name_tag"]
    assert not any(s["used"] for s in found)


def test_a_written_name_tag_is_used():
    # Fine blue script on a yellow label under the mat's lights: the name drawn
    # just before must count, or the next job writes over it.
    found = find_sheets(cv2.imread(str(HERE / "testdata" / "written_tag.jpg")),
                        cv2.imread(str(DEFAULT_LOGO), cv2.IMREAD_GRAYSCALE))["sheets"]
    tags = [s for s in found if s["kind"] == "name_tag"]
    assert len(tags) == 1 and tags[0]["used"]


WHITE_TAGS = cv2.imread(str(HERE / "testdata" / "white_tags.jpg"))


def sizes_at(px_per_mm):
    # A camera straight down, mirrored like the real one.
    return {"homography": [[1 / px_per_mm, 0, 0], [0, -1 / px_per_mm, 0], [0, 0, 1]],
            "card_mm": [101.6, 152.4], "name_tag_mm": [85.5, 56.5], "max_error_mm": 10}


def test_white_tags_are_tags_by_their_logo():
    found = find_sheets(WHITE_TAGS, LOGO)["sheets"]
    assert len(found) == 5
    for s in found:
        assert (s["kind"], s["kind_by"]) == ("name_tag", "logo")
        assert abs(s["logo"]["rotation"] - 180) <= 10
        # The printed lines and labels are not handwriting.
        assert not s["used"]


def test_size_decides_before_the_logo():
    # About 2.6 px/mm in this photo: tag-sized.
    found = find_sheets(WHITE_TAGS, LOGO, sizes_at(2.6))["sheets"]
    assert [(s["kind"], s["kind_by"]) for s in found] == [("name_tag", "size")] * 5
    assert all(s["logo"]["score"] > 0.75 for s in found)
    # At a scale that makes them card-sized, size wins over the logo.
    found = find_sheets(WHITE_TAGS, LOGO, sizes_at(1.46))["sheets"]
    assert [(s["kind"], s["kind_by"]) for s in found] == [("card", "size")] * 5


def test_a_size_that_fits_neither_kind_falls_to_the_logo():
    found = find_sheets(WHITE_TAGS, LOGO, sizes_at(1.9))["sheets"]
    assert [(s["kind"], s["kind_by"]) for s in found] == [("name_tag", "logo")] * 5


def test_blank_cards_are_not_tags_by_a_chance_logo_match():
    for name in ("mat_view.jpg", "black_mat.jpg", "black_mat_glare.jpg", "written_tag.jpg"):
        found = find_sheets(cv2.imread(str(HERE / "testdata" / name)), LOGO)["sheets"]
        cards = [s for s in found if s["kind"] == "card"]
        assert cards and all(s["kind_by"] == "colour" for s in cards), name


def test_cli_takes_sizes():
    raw = (HERE / "testdata" / "white_tags.jpg").read_bytes()
    out = subprocess.run([sys.executable, str(HERE / "find_paper.py"), "sheets", "--sizes", json.dumps(sizes_at(2.6))],
                         input=raw, capture_output=True, check=True)
    assert {s["kind_by"] for s in json.loads(out.stdout)["sheets"]} == {"size"}


AVERY = [{"name": "avery-5144", "border_colour": "blue", "label_mm": [85.7, 59.3], "reads": "landscape"}]


def avery_sheets(img):
    return find_sheets(img, cv2.imread(str(DEFAULT_LOGO), cv2.IMREAD_GRAYSCALE), profiles=AVERY)["sheets"]


def test_avery_tags_are_known_by_their_printed_border():
    # Five white tags with a blue scalloped border: one on a backing with the
    # maker's print, one trimmed flush to the border, three on narrow backing.
    found = avery_sheets(cv2.imread(str(HERE / "testdata" / "avery_5144.jpg")))
    tags = [s for s in found if s["kind"] == "name_tag"]
    assert len(tags) == 5 and len(found) == 5
    assert all(t["kind_by"] == "border" and t["profile"] == "avery-5144" for t in tags)
    # The border is print, not writing.
    assert not any(t["used"] for t in tags)
    # Landscape: the name runs along the long side, from the first corner to the second.
    for t in tags:
        c = np.array(t["corners_px"])
        assert np.linalg.norm(c[1] - c[0]) > 1.2 * np.linalg.norm(c[3] - c[0])


def test_a_name_in_blue_pen_inside_the_border_is_writing():
    img = cv2.imread(str(HERE / "testdata" / "avery_5144.jpg"))
    # A short name in the blue of the border, inside the tag at the bottom middle.
    for x0 in (535, 555, 575, 595):
        cv2.line(img, (x0, 540), (x0 + 8, 570), (160, 100, 60), 2)
    found = avery_sheets(img)
    used = [s for s in found if s["used"]]
    assert len(used) == 1 and used[0]["handwriting"] >= 1
    c = np.array(used[0]["corners_px"]).mean(0)
    assert 520 < c[0] < 630 and 520 < c[1] < 590


def test_without_a_profile_the_border_is_not_looked_for():
    found = find_sheets(cv2.imread(str(HERE / "testdata" / "avery_5144.jpg")),
                        cv2.imread(str(DEFAULT_LOGO), cv2.IMREAD_GRAYSCALE))["sheets"]
    assert not any(s.get("kind_by") == "border" for s in found)
