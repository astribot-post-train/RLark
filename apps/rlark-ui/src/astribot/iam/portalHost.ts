import { UNAUTHORIZED_EVENT } from "../../api.js";

// What the portal needs of the page it runs in; the tests give their own.
export interface PortalHost {
  location: {
    pathname: string;
    search: string;
    hash?: string;
    replace(url: string): void;
    reload(): void;
  };
  fetch(input: string, init: RequestInit): Promise<Response>;
  onUnauthorized(
    listener: (event: { stopImmediatePropagation(): void }) => void,
  ): void;
  cover(message: string): void;
  onPageShow(callback: (persisted: boolean) => void): void;
  onBroadcast(callback: (message: "login" | "logout") => void): void;
  broadcastLogout(): void;
}

const broadcastName = "astribot-iam";

// The portal covers the page once, as it leaves it.
function coverPage(message: string): void {
  const cover = document.createElement("div");
  cover.id = "iam-portal-leaving";
  cover.setAttribute("role", "status");
  cover.textContent = message;
  Object.assign(cover.style, {
    position: "fixed",
    inset: "0",
    zIndex: "2147483647",
    display: "grid",
    placeItems: "center",
    background: "#f6f4fc",
    color: "#403773",
    font: "500 15px/1.5 system-ui, sans-serif",
    pointerEvents: "auto",
  });
  document.body.append(cover);
}

export function browserHost(): PortalHost {
  const channel = new BroadcastChannel(broadcastName);
  return {
    location: window.location,
    fetch: (input, init) => fetch(input, init),
    onUnauthorized: (listener) =>
      window.addEventListener(UNAUTHORIZED_EVENT, listener, true),
    cover: coverPage,
    onPageShow: (callback) =>
      window.addEventListener("pageshow", (event) => callback(event.persisted)),
    onBroadcast: (callback) => {
      channel.onmessage = (event) => callback(event.data);
    },
    broadcastLogout: () => channel.postMessage("logout"),
  };
}
