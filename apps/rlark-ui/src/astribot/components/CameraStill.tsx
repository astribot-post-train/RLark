import type { ReactNode } from "react";
import { bilingual } from "../i18n";
import type { CameraStillPicture } from "./useCameraStill";
import "./CameraVideo.css";

// A still picture and when it was taken, after why there is no video; children stand in while there is none.
export function CameraStill({
  still,
  alt = "",
  reason,
  zh,
  children,
}: {
  still?: CameraStillPicture;
  alt?: string;
  reason?: string;
  zh: boolean;
  children?: ReactNode;
}) {
  if (!still) return children;
  const time = new Date(still.takenAt).toLocaleTimeString(zh ? "zh-CN" : "en-GB", { hour12: false });
  return (
    <span className="camera-video">
      <img src={still.url} alt={alt} />
      <small className="camera-video-note">
        {[reason, `${bilingual(zh)("静态图", "Still")} ${time}`].filter(Boolean).join(" · ")}
      </small>
    </span>
  );
}
