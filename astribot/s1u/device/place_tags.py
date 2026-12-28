"""Where in the hall the robot stands, read off its own hands: each gripper bears a tag (AprilTag 36h11) of the place,
which the head camera sees while the robot looks at its table. The IDs are apps/rlark/astribot/placetags's."""
import time

import cv2
import numpy

import kube
from camera_frames import decoded

PLACE = "rlark.io/place"
PLACES_PER_ROW, FIRST_TAG, LAST_TAG = 5, 20, 199
LOOK_SECONDS = 30.0
SCALE = 3  # an 18 mm tag is some twenty pixels wide in the head's picture, which the detector often misses as it is
cv2.setNumThreads(1)  # each thread of the detector keeps memory of its own: with them the container outgrows its limit
FAMILY = cv2.aruco.getPredefinedDictionary(cv2.aruco.DICT_APRILTAG_36h11)


def place_in(jpeg):
    """The place whose left and right tag are both in the lower half of the head's picture, where the robot's own hands
    are, or None. One tag alone may be another robot's."""
    image = decoded(jpeg, cv2.IMREAD_GRAYSCALE)
    if image is None:
        return None
    hands = cv2.resize(image[image.shape[0] // 2:], None, fx=SCALE, fy=SCALE, interpolation=cv2.INTER_CUBIC)
    _, tags, _ = cv2.aruco.detectMarkers(hands, FAMILY)
    seen = set() if tags is None else {int(tag) - FIRST_TAG for tag in numpy.ravel(tags) if FIRST_TAG <= tag <= LAST_TAG}
    both = [tag // 2 for tag in seen if tag % 2 == 0 and tag + 1 in seen]
    return "%d-%d" % (both[0] // PLACES_PER_ROW + 1, both[0] % PLACES_PER_ROW + 1) if len(both) == 1 else None


def follow_place(cameras, published):
    """The Node's label PLACE kept at the place seen last (``published``: what it says now): hands out of view, or a
    camera that is away, leave it as it is."""
    while True:
        time.sleep(LOOK_SECONDS)
        place = place_in(cameras.jpeg("head")[0]) if cameras.live("head") else None
        if place in (None, published):
            continue
        try:
            kube.patch_node(dict(labels={PLACE: place}))
        except OSError as error:
            print("the place %s is not written: %s" % (place, error), flush=True)
            continue
        kube.say("the robot stands at %s (was %s)" % (place, published))
        published = place
