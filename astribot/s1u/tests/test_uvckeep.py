"""The head camera's stream keeper (orin/uvckeep.c), built for this machine over a libusb that these tests play: what the
driver submits, what is in flight at the host, and how each transfer ends."""
import ctypes
import subprocess
from pathlib import Path

import pytest

SOURCE = Path(__file__).resolve().parents[1] / "orin/uvckeep.c"
COMPLETED, ERROR, CANCELLED, NO_DEVICE = 0, 1, 3, 5
BULK, DEPTH = 2, 0x82
LENGTH = 100  # of a transfer; a payload's last is shorter
# Each function of the library that uvckeep.c calls, handed to the test.
LIBUSB = """
int (*submit)(void *), (*cancel)(void *), (*clear_halt)(void *, unsigned char);
int libusb_submit_transfer(void *transfer) { return submit(transfer); }
int libusb_cancel_transfer(void *transfer) { return cancel(transfer); }
int libusb_clear_halt(void *device, unsigned char endpoint) { return clear_halt(device, endpoint); }
void libusb_free_transfer(void *transfer) {}
void libusb_close(void *device) {}
"""

pytestmark = pytest.mark.skipif(not Path("/usr/include/libusb-1.0/libusb.h").exists(), reason="needs libusb-1.0-0-dev, as the image's test stage has")


class Transfer(ctypes.Structure):
    _fields_ = [("device", ctypes.c_void_p), ("flags", ctypes.c_uint8), ("endpoint", ctypes.c_ubyte), ("type", ctypes.c_ubyte),
                ("timeout", ctypes.c_uint), ("status", ctypes.c_int), ("length", ctypes.c_int), ("actual_length", ctypes.c_int),
                ("callback", ctypes.c_void_p), ("user_data", ctypes.c_void_p), ("buffer", ctypes.c_void_p), ("packets", ctypes.c_int)]


CALLBACK = ctypes.CFUNCTYPE(None, ctypes.POINTER(Transfer))


class Camera:
    """A driver streaming with ``count`` transfers, which submits each one again as the Orbbec SDK does: only whole. It
    puts frames together as the SDK does, from each transfer's UVC header (its length, then the frame ID bit and the end
    of frame bit). It has had one whole frame, unless ``fresh``."""

    def __init__(self, directory, count=8, fresh=False):
        self.log = directory / "uvckeep.log"
        (directory / "libusb.c").write_text(LIBUSB)
        subprocess.run(["gcc", "-shared", "-fPIC", "-o", directory / "libusb.so", directory / "libusb.c"], check=True)
        (directory / "uvckeep.c").write_text(SOURCE.read_text().replace("/tmp/uvckeep.log", str(self.log)).replace(
            "LOG_BYTES 1000000", "LOG_BYTES 1000"))
        subprocess.run(["gcc", "-Wall", "-Werror", "-shared", "-fPIC", "-o", directory / "uvckeep.so", directory / "uvckeep.c",
                        "-Wl,--no-as-needed", directory / "libusb.so", "-ldl", "-lpthread"], check=True)
        self.keeper, libusb = ctypes.CDLL(str(directory / "uvckeep.so")), ctypes.CDLL(str(directory / "libusb.so"))
        self.inflight, self.cleared, self.ended, self.gone, self.frames, self.begun = [], 0, [], False, [], b""
        self.played = [ctypes.CFUNCTYPE(ctypes.c_int, ctypes.c_void_p)(self.submit), ctypes.CFUNCTYPE(ctypes.c_int, ctypes.c_void_p)(lambda transfer: 0),
                       ctypes.CFUNCTYPE(ctypes.c_int, ctypes.c_void_p, ctypes.c_ubyte)(self.clear_halt)]
        for name, function in zip(("submit", "cancel", "clear_halt"), self.played):
            ctypes.c_void_p.in_dll(libusb, name).value = ctypes.cast(function, ctypes.c_void_p).value
        self.callback = CALLBACK(self.called)
        self.buffers = [ctypes.create_string_buffer(LENGTH) for _ in range(count)]
        self.transfers = [Transfer(device=0x1000, endpoint=DEPTH, type=BULK, length=LENGTH, buffer=ctypes.addressof(buffer),
                                   callback=ctypes.cast(self.callback, ctypes.c_void_p)) for buffer in self.buffers]
        for transfer in self.transfers:
            assert self.keeper.libusb_submit_transfer(ctypes.byref(transfer)) == 0
        if not fresh:
            self.end(COMPLETED)
            self.ended, self.frames = [], []

    def submit(self, address):
        if not self.gone:
            self.inflight.append(address)
        return -4 if self.gone else 0

    def clear_halt(self, device, endpoint):
        assert (device, endpoint, self.inflight) == (0x1000, DEPTH, [])  # none in flight: the sequences start together
        self.cleared += 1
        return -4 if self.gone else 0

    def called(self, transfer):
        self.ended.append(transfer.contents.status)
        if transfer.contents.status == COMPLETED:
            payload = ctypes.string_at(transfer.contents.buffer, transfer.contents.actual_length)
            self.begun += payload[payload[0]:]
            if payload[1] & 2:
                self.frames.append(self.begun)
                self.begun = b""
            self.keeper.libusb_submit_transfer(transfer)

    def end(self, status, count=1, payload=b"\x02\x02whole"):
        """The oldest ``count`` transfers in flight end so, those completed with ``payload``."""
        for _ in range(count):
            transfer = Transfer.from_address(self.inflight.pop(0))
            transfer.status, transfer.actual_length = status, len(payload) if status == COMPLETED else 0
            ctypes.memmove(transfer.buffer, payload, transfer.actual_length)
            CALLBACK(transfer.callback)(ctypes.byref(transfer))


def test_a_stream_whose_transfers_all_failed_goes_on(tmp_path):
    camera = Camera(tmp_path)
    camera.end(ERROR, 7)
    assert not camera.cleared and not camera.ended and len(camera.inflight) == 1
    camera.end(ERROR)
    assert camera.cleared == 1 and len(camera.inflight) == 8 and not camera.ended  # the driver saw nothing
    camera.end(COMPLETED, 1, b"the rest of the frame that was cut")
    assert not camera.ended and len(camera.inflight) == 8  # not the driver's: it begins without a header
    camera.end(COMPLETED, 7)
    assert camera.frames == [b"whole"] * 7 and len(camera.inflight) == 8
    assert "endpoint 82: stopped, halt cleared, 8 transfers submitted again" in camera.log.read_text()
    assert camera.log.read_text().count(": brought back ") == 1 and "try 1; so far 1 stops" in camera.log.read_text()


def test_a_first_frame_that_is_cut_is_the_drivers_to_see(tmp_path):
    """How large it would have been is not known: filled up to nothing, it reached the driver short."""
    camera = Camera(tmp_path, fresh=True)
    camera.end(COMPLETED, 1, b"\x02\x01" + b"a" * (LENGTH - 2))
    camera.end(ERROR, 8)
    assert camera.ended == [COMPLETED] + [ERROR] * 8 and not camera.cleared and not camera.frames


def test_a_frame_cut_in_its_middle_is_filled_up_with_zeros(tmp_path):
    """The driver crashes on a short depth frame."""
    camera, head, rest = Camera(tmp_path), b"\x02\x01" + b"a" * (LENGTH - 2), b"\x02\x03" + b"b" * 50
    for payload in (head, head, head, rest):
        camera.end(COMPLETED, 1, payload)
    whole = b"a" * 3 * (LENGTH - 2) + b"b" * 50
    assert camera.frames == [whole]
    camera.end(COMPLETED, 1, head)
    camera.end(ERROR, 8)
    camera.end(COMPLETED, 1, b"c" * LENGTH)
    assert camera.frames[1:] == [b"a" * (LENGTH - 2) + bytes(len(whole) - LENGTH + 2)] and not camera.begun
    camera.end(COMPLETED, 1, b"c" * 50)
    for payload in (head, head, head, rest):
        camera.end(COMPLETED, 1, payload)
    assert camera.frames[2:] == [whole] and len(camera.inflight) == 8


def test_a_single_failed_transfer_is_submitted_with_the_next_whole_one(tmp_path):
    camera = Camera(tmp_path)
    camera.end(ERROR)
    camera.end(COMPLETED)
    assert not camera.cleared and len(camera.inflight) == 8 and not camera.ended
    assert "went on by itself" in camera.log.read_text()


def test_a_link_that_carries_nothing_gives_the_errors_back_to_the_driver(tmp_path):
    camera = Camera(tmp_path)
    camera.end(ERROR, 5 * 8)
    assert camera.cleared == 5 and not camera.ended
    camera.end(ERROR, 8)
    assert camera.cleared == 5 and camera.ended == [ERROR] * 8 and not camera.inflight
    assert "brought back" not in camera.log.read_text() and camera.log.read_text().count("given up after 5 tries") == 1


def test_a_driver_that_stops_gets_every_held_transfer_back(tmp_path):
    camera = Camera(tmp_path)
    camera.end(ERROR, 3)
    for transfer in camera.transfers:
        assert camera.keeper.libusb_cancel_transfer(ctypes.byref(transfer)) == 0
    camera.end(CANCELLED, 5)
    assert camera.ended == [CANCELLED] * 8 and not camera.cleared and not camera.inflight
    # The same handle streaming again is kept again.
    for transfer in camera.transfers:
        camera.keeper.libusb_submit_transfer(ctypes.byref(transfer))
    camera.end(COMPLETED)
    camera.end(ERROR, 8)
    assert camera.cleared == 1 and len(camera.inflight) == 8


def test_a_camera_that_left_the_bus_is_told_to_the_driver(tmp_path):
    camera = Camera(tmp_path)
    camera.end(ERROR, 7)
    camera.end(NO_DEVICE)
    assert camera.ended == [NO_DEVICE] * 8 and not camera.cleared


def test_a_camera_gone_unnoticed_takes_neither_the_halt_nor_a_transfer(tmp_path):
    camera = Camera(tmp_path)
    camera.gone = True
    camera.end(ERROR, 8)
    assert camera.ended == [ERROR] * 8 and "halt NOT cleared" in camera.log.read_text()


def test_a_single_read_is_not_a_stream(tmp_path):
    camera = Camera(tmp_path, count=2)
    camera.end(ERROR, 2)
    assert camera.ended == [ERROR] * 2 and not camera.cleared


def test_the_log_stays_small(tmp_path):
    camera = Camera(tmp_path)
    for _ in range(20):
        camera.end(ERROR, 8)
        camera.end(COMPLETED)
    logs = "".join(path.read_text() for path in tmp_path.glob("uvckeep.log*"))
    assert len(logs) < 2600 and "so far 20 stops" in logs
