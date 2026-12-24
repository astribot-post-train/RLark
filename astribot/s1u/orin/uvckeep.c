/* Keeps the head camera's bulk video streams alive over USB transaction errors: LD_PRELOAD in the vendor's camera
 * driver, whose Orbbec SDK reads the head through libusb (the other cameras are uvcvideo's).
 *
 * One bad packet past the host's retries ends a bulk transfer with an error. The host then restarts the endpoint's
 * SuperSpeed sequence at 0 while the camera's goes on, so every queued transfer fails as well, and the SDK drops each
 * failed transfer: the stream is silent for good. Here the failed transfers are held until one succeeds, or until none
 * is in flight: then the endpoint's halt is cleared first, which puts both sequences at 0. Either way they are
 * submitted again. After LIMIT tries without a whole transfer in between, the errors go to the SDK as before.
 *
 * The camera goes on in the middle of a frame. What is left of that frame is dropped: its transfers no longer begin
 * with a UVC header. The part the SDK already has is filled up with zeros to the last frame's size, for the SDK reads a
 * raw depth frame's full size whatever arrived, and crashes on a short one. What was lost of it reads as no depth.
 * Before a stream's first whole frame that size is not known: until then the errors go to the SDK.
 *
 * It repairs the stream, not the link: each stop it was brought back from is a line of LOG, which
 * remote/camera_facts.py counts. */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <libusb-1.0/libusb.h>

#define LOG "/tmp/uvckeep.log"
#define LOG_BYTES 1000000 /* then it goes on in a new file, this one kept as LOG.old */
#define STREAMS 16
#define TRANSFERS 512 /* held of one stream */
#define KEPT 4096 /* transfers known at a time */
#define STREAM_TRANSFERS 4 /* fewer in flight: a single read, not a stream */
#define LIMIT 5

/* libusb's own function. Found at the first call: every program of the driver's start script loads this library, and
 * only the driver has libusb. */
#define REAL(name) ({ static typeof(&name) real; if (!real) real = dlsym(RTLD_NEXT, #name); real; })

struct stream {
    libusb_device_handle *device;
    unsigned char endpoint;
    int inflight, most, held, tries, stopping;
    int begun, frame, id; /* bytes the SDK has of the frame under way, of the last whole one; the frame ID bit */
    int skipping; /* the rest of a frame is dropped */
    unsigned long stops, failures; /* stops: those it was brought back from */
    time_t said;
    struct timespec first; /* the first failure since the stream last ran */
    struct libusb_transfer *failed[TRANSFERS];
    pthread_mutex_t lock;
};
static struct stream streams[STREAMS];

/* The SDK's callback of each transfer: a hash table by the transfer's address. */
struct kept { struct libusb_transfer *transfer; libusb_transfer_cb_fn callback; };
static struct kept kept[KEPT];
#define FREED ((struct libusb_transfer *)1)
static pthread_mutex_t table = PTHREAD_MUTEX_INITIALIZER; /* of kept, and of which stream is whose */

__attribute__((constructor)) static void start(void)
{
    for (int i = 0; i < STREAMS; i++) pthread_mutex_init(&streams[i].lock, NULL);
}

static void say(const char *format, ...)
{
    char line[300], when[32];
    struct timespec now;
    struct tm local;
    va_list more;
    va_start(more, format);
    vsnprintf(line, sizeof line, format, more);
    va_end(more);
    clock_gettime(CLOCK_REALTIME, &now);
    strftime(when, sizeof when, "%F %T", localtime_r(&now.tv_sec, &local));
    FILE *log = fopen(LOG, "a");
    if (!log) return;
    fprintf(log, "%s.%03ld %d %s\n", when, now.tv_nsec / 1000000, getpid(), line);
    if (ftell(log) > LOG_BYTES) rename(LOG, LOG ".old");
    fclose(log);
}

static struct stream *stream_of(struct libusb_transfer *transfer)
{
    struct stream *found = NULL;
    pthread_mutex_lock(&table);
    for (int i = 0; i < STREAMS && !found; i++) {
        struct stream *s = &streams[i];
        if (!s->device) { s->device = transfer->dev_handle; s->endpoint = transfer->endpoint; }
        if (s->device == transfer->dev_handle && s->endpoint == transfer->endpoint) found = s;
    }
    pthread_mutex_unlock(&table);
    return found;
}

static struct kept *slot(struct libusb_transfer *transfer)
{
    struct kept *found = NULL, *empty = NULL;
    pthread_mutex_lock(&table);
    for (size_t i = ((size_t)transfer >> 4) % KEPT, n = 0; n < KEPT && !found; i = (i + 1) % KEPT, n++) {
        if (kept[i].transfer == transfer) found = &kept[i];
        else if (kept[i].transfer == FREED) empty = empty ? empty : &kept[i];
        else if (!kept[i].transfer) found = empty ? empty : &kept[i];
    }
    if (!found) found = empty;
    found->transfer = transfer;
    pthread_mutex_unlock(&table);
    return found;
}

static long milliseconds(const struct timespec *from, const struct timespec *to)
{
    return (to->tv_sec - from->tv_sec) * 1000 + (to->tv_nsec - from->tv_nsec) / 1000000;
}

/* The held transfers submitted again, the endpoint's halt cleared first where none is in flight (``clear``). Those
 * libusb refuses go to ``lost``. Under the stream's lock. */
static void recover(struct stream *s, int clear, struct libusb_transfer **lost, int *lost_count)
{
    struct timespec now;
    int refused = clear ? REAL(libusb_clear_halt)(s->device, s->endpoint) : 0, again = 0;
    for (int i = 0; i < s->held; i++) {
        if (REAL(libusb_submit_transfer)(s->failed[i]) == 0) again++;
        else lost[(*lost_count)++] = s->failed[i];
    }
    s->inflight += again;
    s->failures += s->held;
    s->held = 0;
    clock_gettime(CLOCK_MONOTONIC, &now);
    if (!clear && now.tv_sec == s->said) return;
    s->said = now.tv_sec;
    say("endpoint %02x: %s, %d transfers submitted again after %ld ms; so far %lu failed transfers", s->endpoint,
        !clear ? "went on by itself" : refused ? "stopped, halt NOT cleared" : "stopped, halt cleared", again,
        milliseconds(&s->first, &now), s->failures);
}

static __thread int filling;

/* The frame of which the SDK has ``begun`` bytes ended for it: zeros up to ``size``, the last with the end of frame bit.
 * ``transfer`` is one of the stream's. */
static void fill(struct libusb_transfer *transfer, int id, int begun, int size)
{
    unsigned char *payload = calloc(1, transfer->length);
    struct libusb_transfer zeros = *transfer;
    zeros.buffer = payload;
    payload[0] = 2; /* bytes of header */
    filling = 1;
    for (int left = size - begun; left > 0; left -= zeros.actual_length - 2) {
        zeros.actual_length = left + 2 < zeros.length ? left + 2 : zeros.length;
        payload[1] = zeros.actual_length == left + 2 ? id | 2 : id;
        slot(transfer)->callback(&zeros);
    }
    filling = 0;
    free(payload);
}

static void completed(struct libusb_transfer *transfer)
{
    struct stream *s = stream_of(transfer);
    struct libusb_transfer *lost[TRANSFERS];
    int lost_count = 0, lost_status = LIBUSB_TRANSFER_ERROR, status = transfer->status, mine = 0;
    int whole = status == LIBUSB_TRANSFER_COMPLETED, last = transfer->actual_length < transfer->length;
    pthread_mutex_lock(&s->lock);
    int begun = whole && s->skipping && !s->stopping ? s->begun : 0;
    pthread_mutex_unlock(&s->lock);
    if (begun) fill(transfer, s->id, begun, s->frame);
    pthread_mutex_lock(&s->lock);
    s->inflight--;
    if (whole && s->tries && s->tries <= LIMIT) {
        struct timespec now;
        clock_gettime(CLOCK_MONOTONIC, &now);
        say("endpoint %02x: brought back after %ld ms, try %d; so far %lu stops", s->endpoint, milliseconds(&s->first, &now),
            s->tries, ++s->stops);
    }
    if (whole) s->tries = 0;
    if (whole && s->skipping && !s->stopping) {
        s->begun = 0;
        s->skipping = !last;
        mine = REAL(libusb_submit_transfer)(transfer) == 0;
        s->inflight += mine;
        if (!mine) transfer->status = LIBUSB_TRANSFER_ERROR;
    } else if (whole && s->most >= STREAM_TRANSFERS) {
        s->id = transfer->buffer[1] & 1;
        s->begun += transfer->actual_length - transfer->buffer[0];
        if (last) { s->frame = s->begun; s->begun = 0; }
    }
    int failed = (status == LIBUSB_TRANSFER_ERROR || status == LIBUSB_TRANSFER_STALL) && !s->stopping;
    if (failed && s->tries == LIMIT) {
        s->tries++;
        say("endpoint %02x: given up after %d tries, the errors go to the driver", s->endpoint, LIMIT);
    }
    if (failed && s->most >= STREAM_TRANSFERS && s->frame && s->tries < LIMIT && s->held < TRANSFERS) {
        if (!s->held && !s->tries) clock_gettime(CLOCK_MONOTONIC, &s->first);
        s->failed[s->held++] = transfer;
        s->skipping = mine = 1;
    }
    if (s->held && !s->inflight && (s->stopping || status == LIBUSB_TRANSFER_NO_DEVICE)) {
        memcpy(lost, s->failed, s->held * sizeof *lost);
        lost_count = s->held;
        lost_status = s->stopping ? LIBUSB_TRANSFER_CANCELLED : LIBUSB_TRANSFER_NO_DEVICE;
        s->held = 0;
    } else if (s->held && !s->inflight) {
        s->tries++;
        recover(s, 1, lost, &lost_count);
    } else if (s->held && !s->stopping && whole) {
        recover(s, 0, lost, &lost_count);
    }
    pthread_mutex_unlock(&s->lock);
    if (!mine) slot(transfer)->callback(transfer);
    for (int i = 0; i < lost_count; i++) {
        lost[i]->status = lost_status;
        slot(lost[i])->callback(lost[i]);
    }
}

int libusb_submit_transfer(struct libusb_transfer *transfer)
{
    if (filling) return 0; /* the SDK gives fill's transfer back */
    int stream = transfer->type == LIBUSB_TRANSFER_TYPE_BULK && transfer->endpoint & LIBUSB_ENDPOINT_IN;
    struct stream *s = stream ? stream_of(transfer) : NULL;
    if (!s) return REAL(libusb_submit_transfer)(transfer);
    if (transfer->callback != completed) {
        slot(transfer)->callback = transfer->callback;
        transfer->callback = completed;
    }
    pthread_mutex_lock(&s->lock);
    if (!s->inflight && !s->held) s->stopping = s->tries = s->most = s->begun = s->frame = s->skipping = 0;
    int result = REAL(libusb_submit_transfer)(transfer);
    if (result == 0 && ++s->inflight > s->most) s->most = s->inflight;
    pthread_mutex_unlock(&s->lock);
    return result;
}

int libusb_cancel_transfer(struct libusb_transfer *transfer)
{
    if (transfer->callback != completed) return REAL(libusb_cancel_transfer)(transfer);
    struct stream *s = stream_of(transfer);
    int held = 0;
    pthread_mutex_lock(&s->lock);
    s->stopping = 1;
    for (int i = 0; i < s->held; i++) held |= s->failed[i] == transfer;
    int result = held ? 0 : REAL(libusb_cancel_transfer)(transfer); /* a held one goes back once the others are */
    pthread_mutex_unlock(&s->lock);
    return result;
}

void libusb_free_transfer(struct libusb_transfer *transfer)
{
    if (transfer && transfer->callback == completed) slot(transfer)->transfer = FREED;
    REAL(libusb_free_transfer)(transfer);
}

void libusb_close(libusb_device_handle *device)
{
    pthread_mutex_lock(&table);
    for (int i = 0; i < STREAMS; i++)
        if (streams[i].device == device) {
            streams[i].device = NULL;
            streams[i].inflight = streams[i].held = streams[i].stops = streams[i].failures = 0;
        }
    pthread_mutex_unlock(&table);
    REAL(libusb_close)(device);
}
