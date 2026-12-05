// What one viewer may open at once (Gateway --camera-max-live-streams-per-user).
export const CAMERA_STREAMS_PER_VIEWER = 96;

export const LIVE_STREAM_CHOICES = [
  1,
  4,
  8,
  12,
  16,
  24,
  32,
  48,
  64,
  96,
  "all",
] as const;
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
