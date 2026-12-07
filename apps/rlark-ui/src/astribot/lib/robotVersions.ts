import type { CameraView, CamerasReport } from "./cameras";

// What a robot runs, as RLark reads it off the robot: the driver from the vendor's record on the x86 (node_profile.sh
// facts), the cameras' driver and the head camera's firmware from the Orin (orin.py), and every camera's USB device
// release from the Orin's bus (the camera service's report).
export interface RobotVersions {
  driver: string;
  cameraDriver: string;
  cameras: Partial<Record<CameraView, string>>;
}

function parse<T>(text: string | undefined): T | undefined {
  try {
    return text ? (JSON.parse(text) as T) : undefined;
  } catch {
    return undefined;
  }
}

// bcdDevice is binary-coded decimal: "5113" is release 51.13 and "0115" is 1.15, as lsusb shows them.
export const usbRelease = (bcd: string) => /^[0-9]{4}$/.test(bcd) ? `${Number(bcd.slice(0, 2))}.${bcd.slice(2)}` : bcd;

export function robotVersions(annotations: Record<string, string> | undefined, cameras: CamerasReport | undefined, zh: boolean): RobotVersions {
  const facts = parse<{ record?: Record<string, string> }>(annotations?.["rlark.io/node-facts"]);
  const orin = parse<{ versions?: { camera_driver?: string; head_firmware?: string } }>(annotations?.["s1u.rlark.io/orin"]);
  const result: RobotVersions = { driver: facts?.record?.["driver version"] ?? "", cameraDriver: orin?.versions?.camera_driver ?? "", cameras: {} };
  for (const [view, camera] of Object.entries(cameras?.cameras ?? {}) as [CameraView, CamerasReport["cameras"][CameraView]][]) {
    const release = camera?.usb?.release;
    if (view === "head" && orin?.versions?.head_firmware) result.cameras.head = `${zh ? "固件" : "firmware"} ${orin.versions.head_firmware}`;
    else if (release) result.cameras[view] = `${zh ? "设备版本" : "Device release"} ${usbRelease(release)}`;
  }
  return result;
}
