// One WHEP session of a station camera: offer, POST, answer, first frame, renewal and teardown. It uses the same
// `request` helper as the JPEG paths so the IAM bearer token is attached once, on the console origin.
import { ApiError, type request } from "../../api.js";
import type { WhepFailure } from "./cameraWhepPlan.js";
import { cameraWhepPath, resolveWhepSession } from "./cameraWhepAddress.js";

/** The card's JPEG stream watchdog. ICE gathering and the first frame share it. */
export const WHEP_ICE_GATHERING_TIMEOUT_MS = 8000;
export const WHEP_FIRST_FRAME_BUDGET_MS = WHEP_ICE_GATHERING_TIMEOUT_MS;
export const WHEP_RENEW_INTERVAL_MS = 6000;
/** Best-effort session DELETE. A hung request must not hold the preview open. */
export const WHEP_DELETE_TIMEOUT_MS = 2000;

export interface StationWhepPreviewOptions {
  streamPath: string;
  namespace: string;
  origin: string;
  request: typeof request;
  video: HTMLVideoElement;
  onPlaying: () => void;
  onFailure: (failure: WhepFailure) => void;
}

class WhepControlError extends Error {
  constructor(readonly failure: WhepFailure) {
    super(failure.detail);
    this.name = "WhepControlError";
  }
}

function failureFromStatus(status: number, detail: string): WhepFailure {
  if (status === 401 || status === 403)
    return { kind: "unauthorized", status, detail };
  if (status === 429) return { kind: "rate-limited", status, detail };
  return { kind: "technical", status, detail };
}

function failureFromError(error: unknown): WhepFailure {
  if (error instanceof WhepControlError) return error.failure;
  if (error instanceof ApiError) return failureFromStatus(error.status, error.message);
  return { kind: "technical", detail: (error as Error).message };
}

function waitForIceGathering(peer: RTCPeerConnection, signal: AbortSignal): Promise<void> {
  if (peer.iceGatheringState === "complete") return Promise.resolve();
  const listening = new AbortController();
  let timer = 0;
  return new Promise<void>((resolve, reject) => {
    const onState = () => {
      if (peer.iceGatheringState === "complete") resolve();
    };
    peer.addEventListener("icegatheringstatechange", onState, { signal: listening.signal });
    signal.addEventListener("abort", () => reject(signal.reason), { signal: listening.signal });
    timer = setTimeout(
      () => reject(new WhepControlError({ kind: "technical", detail: "ice-gathering-timeout" })),
      WHEP_ICE_GATHERING_TIMEOUT_MS,
    );
  }).finally(() => {
    clearTimeout(timer);
    listening.abort();
  });
}

// DELETE is 202 from the Gateway and only best-effort here: it settles at the timeout even when the request hangs.
// The caller has released the peer connection before this runs.
function deleteSession(url: string, send: typeof request): Promise<void> {
  const controller = new AbortController();
  return new Promise((resolve) => {
    const timer = setTimeout(() => {
      controller.abort();
      resolve();
    }, WHEP_DELETE_TIMEOUT_MS);
    void send(url, { method: "DELETE", signal: controller.signal, keepalive: true })
      .catch(() => undefined)
      .finally(() => {
        clearTimeout(timer);
        resolve();
      });
  });
}

// One WHEP session: open (offer, POST, answer), watch for the first frame, renew, and tear down once. Aborting the
// attempt ends it: it cancels the request in flight and removes the session's event listeners.
export class StationWhepPreview {
  private readonly attempt = new AbortController();
  private readonly signal = this.attempt.signal;
  private peer: RTCPeerConnection | undefined;
  private stream: MediaStream | undefined;
  private sessionUrl: string | undefined;
  private renewTimer = 0;
  private firstFrameTimer = 0;
  private frameHandle = 0;
  private closing: Promise<void> | undefined;
  private readonly openSettled: Promise<void>;

  constructor(private readonly options: StationWhepPreviewOptions) {
    this.openSettled = this.open();
  }

  async stop() {
    this.attempt.abort();
    await this.openSettled;
    await this.deleteAndClose();
  }

  private async open() {
    try {
      const peer = new RTCPeerConnection();
      this.peer = peer;
      const offer = await this.gatherOffer(peer);
      if (this.signal.aborted) return;
      const { answer, sessionUrl } = await this.postOffer(offer);
      if (this.signal.aborted) return;
      await peer.setRemoteDescription({ type: "answer", sdp: answer });
      if (this.signal.aborted) return;
      this.watch(peer, sessionUrl);
    } catch (error) {
      this.fail(failureFromError(error));
    }
  }

  // Non-trickle: the POST body is the gathered offer, not a partial one.
  private async gatherOffer(peer: RTCPeerConnection): Promise<string> {
    peer.addTransceiver("video", { direction: "recvonly" });
    const offer = await peer.createOffer();
    this.signal.throwIfAborted();
    await peer.setLocalDescription(offer);
    this.signal.throwIfAborted();
    await waitForIceGathering(peer, this.signal);
    const sdp = peer.localDescription?.sdp ?? "";
    if (!sdp.trim()) throw new WhepControlError({ kind: "technical", detail: "empty offer sdp" });
    return sdp;
  }

  private async postOffer(offer: string): Promise<{ answer: string; sessionUrl: string }> {
    const { streamPath, namespace, origin } = this.options;
    const postPath = cameraWhepPath(streamPath);
    const response = await this.options.request(postPath, {
      method: "POST",
      headers: { "Content-Type": "application/sdp", Accept: "application/sdp" },
      body: offer,
      signal: this.signal,
    });
    const session = resolveWhepSession(response.headers.get("Location"), namespace, origin, postPath);
    // Kept before the answer is judged: a refused session is deleted too.
    if (session.ok) this.sessionUrl = session.url;
    // Gateway create is 201; `request` has already thrown for an error status.
    if (response.status !== 201) throw new WhepControlError(failureFromStatus(response.status, "unexpected whep status"));
    if (!session.ok) throw new WhepControlError({ kind: "technical", detail: `whep location ${session.reason}` });
    const answer = await response.text();
    if (!answer.trim()) throw new WhepControlError({ kind: "technical", detail: "empty answer sdp" });
    return { answer, sessionUrl: session.url };
  }

  // ICE, video and track errors fail the session; so does a track that never produces a frame within the first-frame
  // budget (not a second retry loop). The session is renewed on an interval while it lives.
  private watch(peer: RTCPeerConnection, sessionUrl: string) {
    const { signal } = this;
    const failTechnical = (detail: string) => this.fail({ kind: "technical", detail });
    const [{ track }] = peer.getReceivers();
    if (track.readyState === "ended") return failTechnical("track ended");
    track.addEventListener("ended", () => failTechnical("track ended"), { signal });
    this.options.video.addEventListener("error", () => failTechnical("video error"), { signal });
    peer.addEventListener("iceconnectionstatechange", () => {
      const state = peer.iceConnectionState;
      if (state === "failed" || state === "disconnected") failTechnical(`ice ${state}`);
    }, { signal });
    this.firstFrameTimer = setTimeout(() => failTechnical("first-frame timeout"), WHEP_FIRST_FRAME_BUDGET_MS);
    this.renewTimer = setInterval(() => void this.renew(sessionUrl), WHEP_RENEW_INTERVAL_MS);
    this.show(track);
  }

  private show(track: MediaStreamTrack) {
    const { video, onPlaying } = this.options;
    this.stream = new MediaStream([track]);
    video.srcObject = this.stream;
    // Autoplay rejection leaves the first-frame timeout in effect.
    void video.play().catch(() => {});
    const checkFrame = () => {
      // HAVE_CURRENT_DATA requires a frame at the current playback position.
      // Track unmute and dimensions alone may arrive before decoding.
      if (track.muted || video.readyState < 2 || video.videoWidth === 0) {
        this.frameHandle = requestAnimationFrame(checkFrame);
        return;
      }
      clearTimeout(this.firstFrameTimer);
      onPlaying();
    };
    this.frameHandle = requestAnimationFrame(checkFrame);
  }

  private async renew(sessionUrl: string) {
    try {
      const response = await this.options.request(sessionUrl, { method: "PUT", signal: this.signal });
      // Gateway renew is 204. 202 is the DELETE status and is not a renew.
      if (response.status !== 204) this.fail(failureFromStatus(response.status, "whep renew failed"));
    } catch (error) {
      // 404 means the session is already gone: technical, so the caller snapshots
      // and may start MJPEG inside the existing budget. 401/403 do not fall back.
      this.fail(failureFromError(error));
    }
  }

  // Reports the first failure only; a session that was stopped has none.
  private fail(failure: WhepFailure) {
    if (this.signal.aborted) return;
    this.attempt.abort();
    void this.deleteAndClose();
    this.options.onFailure(failure);
  }

  private deleteAndClose(): Promise<void> {
    this.closing ??= this.release();
    return this.closing;
  }

  // The peer goes before DELETE: a hung teardown must not keep the transceiver, the camera track, or the UI fallback
  // waiting on the network. The video may already show a newer session's stream, which stays.
  private release(): Promise<void> {
    clearInterval(this.renewTimer);
    clearTimeout(this.firstFrameTimer);
    cancelAnimationFrame(this.frameHandle);
    const { video } = this.options;
    if (this.stream && video.srcObject === this.stream) video.srcObject = null;
    this.peer?.getReceivers().forEach((receiver) => receiver.track.stop());
    this.peer?.close();
    return this.sessionUrl ? deleteSession(this.sessionUrl, this.options.request) : Promise.resolve();
  }
}

// Keep a granted preview alive across a temporary Gateway capacity response.
// Its owner cancels the retry when the preview is no longer scheduled.
export function startScheduledStationWhepPreview(options: StationWhepPreviewOptions): { stop: () => Promise<void> } {
  let retryTimer = 0;
  let retryDelayMs = 1000;
  const start = () =>
    new StationWhepPreview({
      ...options,
      onPlaying: () => {
        retryDelayMs = 1000;
        options.onPlaying();
      },
      onFailure: (failure) => {
        options.onFailure(failure);
        if (failure.kind !== "rate-limited") return;
        retryTimer = setTimeout(() => {
          preview = start();
        }, retryDelayMs);
        retryDelayMs = Math.min(retryDelayMs * 2, 4000);
      },
    });
  let preview = start();
  return {
    stop: () => {
      clearTimeout(retryTimer);
      return preview.stop();
    },
  };
}
