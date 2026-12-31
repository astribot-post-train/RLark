// Plays one robot camera in a muted <video>: H.264 as fragmented MP4 over a WebSocket, one frame a message, through
// MediaSource. RLark's console and Fleet's Dashboard each keep the same copy of this file; change both together.

// Where the video relay listens inside the office. From outside it is behind the page's own HTTPS address.
const RELAY_PORT = 8890;
const CODEC = 'video/mp4; codecs="avc1.42C01F"';
const NO_PICTURE_MS = 3000;

export type CameraPlayerEvents = {
  // A picture is on screen: the first one, or the first after onWaiting.
  onPlaying: () => void;
  // Three seconds without a new picture. The connection stays; the caller decides whether to open another.
  onWaiting: () => void;
  // The video ended by itself, with the WebSocket's close code and reason, or code 0 when the browser cannot play it.
  onEnd: (code: number, reason: string) => void;
};

function relayAddress(path: string) {
  return location.protocol === "https:"
    ? `wss://${location.host}${path}`
    : `ws://${location.hostname}:${RELAY_PORT}${path}`;
}

// path starts with /rlark/ or /fleet/ and carries its query. Returns what stops the video and empties the element.
export function playCamera(
  video: HTMLVideoElement,
  path: string,
  { onPlaying, onWaiting, onEnd }: CameraPlayerEvents,
): () => void {
  // An iPhone has only ManagedMediaSource, which TypeScript's DOM types do not know, and an older one neither.
  const browser = globalThis as { ManagedMediaSource?: typeof MediaSource; MediaSource?: typeof MediaSource };
  const Source = browser.ManagedMediaSource ?? browser.MediaSource;
  // Firefox before 132 has no requestVideoFrameCallback, which is how a picture on screen is noticed.
  if (!Source?.isTypeSupported(CODEC) || !("requestVideoFrameCallback" in video)) {
    const told = setTimeout(() => onEnd(0, "这个浏览器不能播放视频，请升级浏览器"));
    return () => clearTimeout(told);
  }
  const source = new Source();
  const sourceURL = URL.createObjectURL(source);
  const socket = new WebSocket(relayAddress(path));
  const waiting: ArrayBuffer[] = [];
  let buffer: SourceBuffer | undefined; // none until the source has opened
  let playing = false;
  let frameRequest = 0;
  let noPicture = setTimeout(onWaiting, NO_PICTURE_MS);

  const append = () => {
    if (!buffer || source.readyState !== "open" || buffer.updating) return;
    const held = buffer.buffered;
    // The browser itself would keep far more of what was played: over 100 MB a video.
    if (held.length && video.currentTime - held.start(0) > 10) buffer.remove(0, video.currentTime - 5);
    else if (waiting.length) buffer.appendBuffer(waiting.shift()!);
  };

  const followNewest = () => {
    const held = video.buffered;
    if (held.length) {
      const start = held.start(held.length - 1);
      const newest = held.end(held.length - 1);
      const behind = newest - video.currentTime;
      // Far behind, or before a gap of frames the relay dropped: on to the newest picture.
      if (behind > 0.8 || video.currentTime < start) video.currentTime = Math.max(start, newest - 0.1);
      video.playbackRate = behind > 0.35 ? 1.1 : 1;
      if (video.paused) video.play().catch(() => {});
    }
    append();
  };

  const presented = () => {
    clearTimeout(noPicture);
    noPicture = setTimeout(() => {
      playing = false;
      onWaiting();
    }, NO_PICTURE_MS);
    if (!playing) {
      playing = true;
      onPlaying();
    }
    frameRequest = video.requestVideoFrameCallback(presented);
  };

  const stop = () => {
    clearTimeout(noPicture);
    video.cancelVideoFrameCallback(frameRequest);
    video.onerror = null;
    source.onsourceopen = null;
    socket.onmessage = null;
    socket.onclose = null;
    socket.close();
    URL.revokeObjectURL(sourceURL);
    video.removeAttribute("src");
    video.load();
  };
  const end = (code: number, reason: string) => {
    stop();
    onEnd(code, reason);
  };

  source.onsourceopen = () => {
    buffer = source.addSourceBuffer(CODEC);
    source.duration = Infinity;
    buffer.onupdateend = followNewest;
    append();
  };
  socket.binaryType = "arraybuffer";
  // The empty answer says the frame has arrived; the relay sends no more than a few ahead of it.
  socket.onmessage = ({ data }: MessageEvent<ArrayBuffer>) => {
    waiting.push(data);
    append();
    socket.send("");
  };
  socket.onclose = ({ code, reason }) => end(code, reason);
  video.onerror = () => end(0, video.error?.message ?? "");
  video.disableRemotePlayback = true;
  video.src = sourceURL;
  frameRequest = video.requestVideoFrameCallback(presented);
  return stop;
}
