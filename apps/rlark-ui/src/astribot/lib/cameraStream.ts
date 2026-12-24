import { withWebBase } from "./webBase.js";

export interface CameraFrame {
  jpeg: Uint8Array<ArrayBuffer>;
  capturedAtMs?: number;
  ageSeconds?: number;
}

// A stream that sends nothing for this long has ended.
const STREAM_WATCHDOG_MS = 8000;

// The messages of a stream's WebSocket, until it closes, the viewer leaves, or none was taken for the watchdog's time.
class FrameSocket {
  ended = false;
  refusal = "";
  private readonly socket: WebSocket;
  private readonly messages: ArrayBuffer[] = [];
  private wake = () => {};
  private watchdog = 0;

  constructor(path: string, private readonly signal: AbortSignal) {
    const protocol = location.protocol === "https:" ? "wss:" : "ws:";
    this.socket = new WebSocket(`${protocol}//${location.host}${withWebBase(path)}`);
    this.socket.binaryType = "arraybuffer";
    this.socket.onmessage = (event: MessageEvent<ArrayBuffer>) => {
      this.messages.push(event.data);
      this.wake();
    };
    this.socket.onclose = (event) => {
      this.refusal = event.reason;
      this.end();
    };
    signal.addEventListener("abort", this.end);
    this.restartWatchdog();
  }

  take(): ArrayBuffer | undefined {
    const message = this.messages.shift();
    if (message) this.restartWatchdog();
    return message;
  }

  // Settles with the next message or the end.
  change(): Promise<void> {
    return new Promise((resolve) => {
      this.wake = resolve;
    });
  }

  acknowledge() {
    this.socket.send("");
  }

  close() {
    clearTimeout(this.watchdog);
    this.signal.removeEventListener("abort", this.end);
    this.socket.close();
  }

  private readonly end = () => {
    this.ended = true;
    this.wake();
  };

  private restartWatchdog() {
    clearTimeout(this.watchdog);
    this.watchdog = setTimeout(this.end, STREAM_WATCHDOG_MS);
  }
}

// A live camera stream over a WebSocket, which takes none of the six HTTP/1.1
// connections the page's own requests share. Each message is one frame; it is
// answered once the caller has taken it, so the Gateway never sends a viewer
// more than it keeps up with. The session's cookie authenticates it. A stream
// the Gateway refuses or cannot start fails with the reason it closes with.
export async function* cameraFrames(path: string, signal: AbortSignal): AsyncGenerator<CameraFrame> {
  const socket = new FrameSocket(path, signal);
  let lastFrame: Uint8Array | undefined;
  try {
    while (!socket.ended) {
      const message = socket.take();
      if (!message) {
        await socket.change();
        continue;
      }
      const frame = parseCameraFrame(message);
      // Repeated pictures still prove the connection is alive and require an ACK.
      if (!sameCameraFrame(lastFrame, frame.jpeg)) {
        lastFrame = frame.jpeg;
        yield frame;
      }
      socket.acknowledge();
    }
    if (socket.refusal) throw new Error(socket.refusal);
  } finally {
    socket.close();
  }
}

// The frame's headers, an empty line and the JPEG.
export function parseCameraFrame(message: ArrayBuffer): CameraFrame {
  const text = new TextDecoder("latin1").decode(
    new Uint8Array(message, 0, Math.min(message.byteLength, 1024)),
  );
  const end = text.indexOf("\r\n\r\n");
  if (end < 0) throw new Error("Invalid camera frame");
  const headers = text.slice(0, end);
  return {
    jpeg: new Uint8Array(message, end + 4),
    capturedAtMs: numericHeader(headers, "x-camera-capture-ms"),
    ageSeconds: numericHeader(headers, "x-age-seconds"),
  };
}

function numericHeader(headers: string, name: string): number | undefined {
  const value = new RegExp(`^${name}:\\s*(\\d+(?:\\.\\d+)?)\\s*$`, "im").exec(headers)?.[1];
  return value === undefined ? undefined : Number(value);
}

export function sameCameraFrame(
  previous: Uint8Array | undefined,
  next: Uint8Array,
): boolean {
  return (
    previous?.length === next.length &&
    next.every((byte, index) => previous[index] === byte)
  );
}
