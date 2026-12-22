import type { CameraView, CamerasReport } from "./cameras";
import { bilingual } from "../i18n.js";
import { parseAnnotation } from "./annotation.js";

// What a robot runs, as RLark reads it off the robot: the driver from the vendor's record on the x86 (node_profile.sh
// facts), the cameras' driver and the head camera's firmware from the Orin (orin.py), and every camera's USB device
// release from the Orin's bus (the camera service's report), and the images the robot's Pod runs (the tuner's report).
export interface RobotVersions {
  driver: string;
  images: string;
  cameraDriver: string;
  cameras: Partial<Record<CameraView, string>>;
}

// bcdDevice is binary-coded decimal: "5113" is release 51.13 and "0115" is 1.15, as lsusb shows them.
const usbRelease = (bcd: string) =>
  /^[0-9]{4}$/.test(bcd) ? `${Number(bcd.slice(0, 2))}.${bcd.slice(2)}` : bcd;

type NodeFacts = { record?: Record<string, string> };
type OrinReport = { versions?: { camera_driver?: string; head_firmware?: string } };
type PodImages = { robot?: string; device?: string };

// A digest's first 8 hex digits, as the team names the images it ships.
const shortDigest = (image = "") => image.split("@sha256:")[1]?.slice(0, 8);

export function robotVersions(
  annotations: Record<string, string> = {},
  cameras: CamerasReport | undefined,
  zh: boolean,
): RobotVersions {
  const t = bilingual(zh);
  const facts = parseAnnotation<NodeFacts>(annotations["rlark.io/node-facts"], {});
  const orin = parseAnnotation<OrinReport>(annotations["s1u.rlark.io/orin"], {});
  const images = parseAnnotation<PodImages>(annotations["rlark.io/images"], {});
  const imageLabels = [
    [t("RLark 镜像", "RLark image"), shortDigest(images.robot)],
    [t("设备层镜像", "Device image"), shortDigest(images.device)],
  ];

  const releases: RobotVersions["cameras"] = {};
  for (const [view, camera] of Object.entries(cameras?.cameras ?? {})) {
    const release = camera.usb?.release;
    if (release) releases[view as CameraView] = `${t("设备版本", "Device release")} ${usbRelease(release)}`;
  }
  // The head camera's own firmware says more than its USB device release.
  const headFirmware = orin.versions?.head_firmware;
  if (cameras?.cameras.head && headFirmware) releases.head = `${t("固件", "firmware")} ${headFirmware}`;

  return {
    driver: facts.record?.["driver version"] ?? "",
    images: imageLabels
      .filter(([, digest]) => digest)
      .map(([label, digest]) => `${label} ${digest}`)
      .join(" · "),
    cameraDriver: orin.versions?.camera_driver ?? "",
    cameras: releases,
  };
}
