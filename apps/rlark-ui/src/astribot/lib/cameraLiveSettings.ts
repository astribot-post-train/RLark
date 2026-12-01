// What one viewer may open at once (Gateway --camera-max-live-streams-per-user).
export const CAMERA_STREAMS_PER_VIEWER = 12;

export const LIVE_STREAM_CHOICES = [1, 3, 6, 9, 12, "all"] as const;
export type LiveStreamChoice = (typeof LIVE_STREAM_CHOICES)[number];

// How many robots stream at once; "all" is every robot on the page, as far as the Gateway lets one viewer.
export function liveStreamLimit(
  choice: LiveStreamChoice,
  robotsOnPage: number,
): number {
  return choice === "all"
    ? Math.min(Math.max(robotsOnPage, 1), CAMERA_STREAMS_PER_VIEWER)
    : choice;
}
