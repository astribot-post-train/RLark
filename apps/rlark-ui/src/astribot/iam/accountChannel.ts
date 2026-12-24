// What a tab tells the others when the browser's account changes. Apart from portal.ts, whose import starts the
// console's own session: the sign-in page speaks here too.
export type AccountMessage = "login" | "logout";

export function openAccountChannel(): BroadcastChannel {
  return new BroadcastChannel("astribot-iam");
}
