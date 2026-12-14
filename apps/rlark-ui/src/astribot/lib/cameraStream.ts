import { withWebBase } from "./webBase.js";

export interface CameraFrame {
  jpeg: Uint8Array<ArrayBuffer>;
  capturedAtMs?: number;
  ageSeconds?: number;
}

// A live camera stream over a WebSocket, which takes none of the six HTTP/1.1
// connections the page's own requests share. Each message is one frame; it is
// answered once the caller has taken it, so the Gateway never sends a viewer
// more than it keeps up with. The session's cookie authenticates it. A stream
// the Gateway refuses or cannot start fails with the reason it closes with.
export async function* cameraFrames(
  path: string,
  signal: AbortSignal,
): AsyncGenerator<CameraFrame> {
  const protocol = location.protocol === "https:" ? "wss:" : "ws:";
  const socket = new WebSocket(
    `${protocol}//${location.host}${withWebBase(path)}`,
  );
  socket.binaryType = "arraybuffer";
  const messages: ArrayBuffer[] = [];
  let ended = false;
  let refusal = "";
  let wake = () => {};
  const end = () => {
    ended = true;
    wake();
  };
  socket.onmessage = (event: MessageEvent<ArrayBuffer>) => {
    messages.push(event.data);
    wake();
  };
  socket.onclose = (event) => {
    refusal = event.reason;
    end();
  };
  signal.addEventListener("abort", end);
  let lastFrame: Uint8Array | undefined;
  let watchdog = setTimeout(end, 8000);
  try {
    while (!ended) {
      const message = messages.shift();
      if (message) {
        // Repeated pictures still prove the connection is alive and require an ACK.
        clearTimeout(watchdog);
        watchdog = setTimeout(end, 8000);
        const frame = parseCameraFrame(message);
        if (!sameCameraFrame(lastFrame, frame.jpeg)) {
          lastFrame = frame.jpeg;
          yield frame;
        }
        socket.send("");
      } else {
        await new Promise<void>((resolve) => {
          wake = resolve;
        });
      }
    }
    if (refusal) throw new Error(refusal);
  } finally {
    clearTimeout(watchdog);
    signal.removeEventListener("abort", end);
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
  const stamp = Number(
    /^x-camera-capture-ms:\s*(\d+(?:\.\d+)?)\s*$/im.exec(headers)?.[1],
  );
  const age = Number(
    /^x-age-seconds:\s*(\d+(?:\.\d+)?)\s*$/im.exec(headers)?.[1],
  );
  return {
    jpeg: new Uint8Array(message, end + 4),
    capturedAtMs: Number.isFinite(stamp) && stamp > 0 ? stamp : undefined,
    ageSeconds: Number.isFinite(age) && age >= 0 ? age : undefined,
  };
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
