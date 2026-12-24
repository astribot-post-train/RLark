"""NTP both ways, for the robot's clock (clock.py): the site's time source asked (measure), and the robot's own network
answered (serve). Standard library only."""
import socket
import struct
import time

EXCHANGE_SECONDS = 2.0  # a link queued for most of a second still answers
RETRY_SERVE_SECONDS = 16  # the robot's network not up yet, or gone
NTP_EPOCH = 2208988800  # seconds from 1900 to 1970


def offset_of(reply, sent, received):
    """(seconds this clock is ahead of the server, round trip) from an NTP reply and this clock's send and receive
    times."""
    fields = struct.unpack("!12I", reply[:48])
    server_received = fields[8] - NTP_EPOCH + fields[9] / 2 ** 32
    server_sent = fields[10] - NTP_EPOCH + fields[11] / 2 ** 32
    offset = ((sent - server_received) + (received - server_sent)) / 2
    return offset, (received - sent) - (server_sent - server_received)


def measure(source, exchanges=4):
    """(offset, round trip) of this system clock to ``source`` (seconds ahead), from the exchange with the shortest
    round trip. A lost exchange is skipped; OSError when none was answered. A reply is matched to its request by the
    transmit time echoed back, so a late one is never taken for the next."""
    samples = []
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as connection:
        connection.settimeout(EXCHANGE_SECONDS)
        for _ in range(exchanges):
            sent = time.time()
            stamp = struct.pack("!2I", int(sent) + NTP_EPOCH, int(sent % 1 * 2 ** 32))
            connection.sendto(b"\x23" + bytes(39) + stamp, (source, 123))  # version 4, client
            try:
                while (reply := connection.recv(64))[24:32] != stamp:
                    pass
            except socket.timeout:
                continue
            samples.append(offset_of(reply, sent, time.time()))
    if not samples:
        raise OSError("%s answered none of %d exchanges" % (source, exchanges))
    return min(samples, key=lambda sample: sample[1])


def answer(request, received, now):
    """An NTP server's reply (version of the request, server mode, stratum 3) to ``request``, received at ``received``
    and sent at ``now`` (this clock's seconds)."""
    def stamp(seconds):
        seconds += NTP_EPOCH
        return struct.pack("!2I", int(seconds), int(seconds % 1 * 2 ** 32))
    version = request[0] >> 3 & 7
    # Leap, version and mode, stratum, poll, precision, root delay and dispersion, reference; then the reference's time,
    # the client's own transmit time, when it was received and when this is sent.
    head = struct.pack("!BBbb2I4s", version << 3 | 4, 3, 6, -20, 0, 0, b"RLK\0")
    return head + stamp(now) + request[40:48] + stamp(received) + stamp(now)


def answer_requests(address):
    """Every request at ``address`` answered, until its network is gone (OSError)."""
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as server:
        server.bind((address, 123))
        while True:
            request, client = server.recvfrom(512)
            received = time.time()
            if len(request) >= 48:
                server.sendto(answer(request, received, time.time()), client)


def serve(address):
    """NTP for the robot's own network (its Orin, whose start script sets its clock by it before its time chain starts:
    S1U_ORIN_NTP_NAMES), from this host's clock. The network may come up after this container or go away."""
    while True:
        try:
            answer_requests(address)
        except OSError as error:
            print("NTP for the Orin is not served on %s, again in %d s: %s" % (
                address, RETRY_SERVE_SECONDS, error), flush=True)
            time.sleep(RETRY_SERVE_SECONDS)
