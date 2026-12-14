import { parseAnnotation } from "./annotation.js";

// The VR headsets on a robot's Orin, as s1u-robot's orin container publishes them (Node annotation rlark.io/vr). A state
// to show only: nothing about the robot's use depends on it.
export interface VRHeadset { serial: string; name: string; usb: string; browser: boolean | null; devtools: boolean | null }
// prompt: the key the Orin's adb server asks a headset to trust; site: RLark's site key it also offers.
export interface VRKey { role: "prompt" | "site"; public: string; fingerprint: string }
export interface RobotVR { state: string; headsets: VRHeadset[]; keys: VRKey[] }

export function parseRobotVR(raw: string | undefined): RobotVR | null {
  const vr = parseAnnotation<RobotVR | null>(raw, null);
  return vr && Array.isArray(vr.headsets) ? vr : null;
}

// One headset as people at the robot read it: usable, or what keeps it from use.
export function headsetState(headset: VRHeadset, zh: boolean): { text: string; tone: "ready" | "warn" } {
  if (headset.usb === "device" && headset.browser) return { text: zh ? "可用" : "Ready", tone: "ready" };
  const text: Record<string, [string, string]> = {
    unauthorized: ["USB 未授权", "USB not allowed"], device: ["没有浏览器", "No browser"], offline: ["USB 离线", "USB offline"],
    no_adb: ["adb 未运行", "adb not running"], absent: ["adb 没看到", "Not seen by adb"],
  };
  const [cn, en] = text[headset.usb] ?? [headset.usb, headset.usb];
  return { text: zh ? cn : en, tone: "warn" };
}
