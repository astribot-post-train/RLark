// Two videos a robot stay under the 255 WebSockets a browser opens to one address.
export const LIVE_ROBOTS_PER_PAGE = 96;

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

// How many robots stream at once; "all" is every robot on the page, up to what a browser opens.
export function liveStreamLimit(
  choice: LiveStreamChoice,
  robotsOnPage: number,
): number {
  return choice === "all"
    ? Math.min(Math.max(robotsOnPage, 1), LIVE_ROBOTS_PER_PAGE)
    : choice;
}
