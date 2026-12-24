// A browser's part of the video for smoke.sh: viewer.mjs <relay> <quality> <seconds> <file> answers each message and
// writes the video to the file; prints how the relay ended it, if it did.
import { createWriteStream } from "node:fs";

const [relay, quality, seconds, file] = process.argv.slice(2);
const video = createWriteStream(file);
const socket = new WebSocket(`ws://${relay}/fleet/api/robots/robot/cameras/head/video?quality=${quality}`, {
  headers: { origin: `http://${relay}` },
});
socket.binaryType = "arraybuffer";
socket.onmessage = ({ data }) => {
  video.write(new Uint8Array(data));
  socket.send(new Uint8Array());
};
socket.onclose = ({ code, reason }) => {
  console.log(`ended ${code} ${reason}`);
  video.end(() => process.exit());
};
setTimeout(() => socket.close(), seconds * 1000);
