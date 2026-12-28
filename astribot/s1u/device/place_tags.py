"""Where in the hall the robot stands, read off its own hands: each gripper bears a tag (AprilTag 36h11) of the place,
which the head camera sees while the robot looks at its table. The IDs are apps/rlark/astribot/placetags's."""
import time

import cv2
import numpy

import kube
from camera_frames import decoded

PLACE = "rlark.io/place"
PLACES_PER_ROW, FIRST_TAG, LAST_TAG = 5, 20, 259
LOOK_SECONDS = 30.0
SCALE = 2  # a 16 mm tag is some twenty pixels wide in the head's picture, which the detector often misses as it is
cv2.setNumThreads(1)  # each thread of the detector keeps memory of its own: with them the container outgrows its limit
FAMILY = cv2.aruco.getPredefinedDictionary(cv2.aruco.DICT_APRILTAG_36h11)


def place_in(jpeg):
    """The place of the tags on the robot's own hands, or None: in the lower half of the head's picture, the left tag on
    the left and the right one on the right. One hand is enough, as a shiny tape often hides the other's tag."""
    image = decoded(jpeg, cv2.IMREAD_GRAYSCALE)
    if image is None:
        return None
    hands = cv2.resize(image[image.shape[0] // 2:], None, fx=SCALE, fy=SCALE, interpolation=cv2.INTER_CUBIC)
    # A cell is about two pixels: with less of its blurred edge left out (the default) OpenCV 4.2 misses most tags.
    reading = cv2.aruco.DetectorParameters_create()
    reading.perspectiveRemoveIgnoredMarginPerCell = 0.25
    corners, tags, _ = cv2.aruco.detectMarkers(hands, FAMILY, parameters=reading)
    places = set()
    for corner, tag in zip(corners, [] if tags is None else numpy.ravel(tags)):
        place, right = divmod(int(tag) - FIRST_TAG, 2)
        if FIRST_TAG <= tag <= LAST_TAG and right == (corner[..., 0].mean() > hands.shape[1] / 2):
            places.add("%d-%d" % (place // PLACES_PER_ROW + 1, place % PLACES_PER_ROW + 1))
    return places.pop() if len(places) == 1 else None


def follow_place(cameras, published):
    """The Node's label PLACE kept at the place seen last (``published``: what it says now): hands out of view, or a
    camera that is away, leave it as it is, and a new place counts once two looks in a row saw it."""
    before = None
    while True:
        time.sleep(LOOK_SECONDS)
        place = place_in(cameras.jpeg("head")[0]) if cameras.live("head") else None
        before, again = place, place == before
        if place in (None, published) or not again:
            continue
        try:
            kube.patch_node(dict(labels={PLACE: place}))
        except OSError as error:
            print("the place %s is not written: %s" % (place, error), flush=True)
            continue
        kube.say("the robot stands at %s (was %s)" % (place, published))
        published = place
