import { useEffect, useRef, useState, type ReactNode } from "react";
import { bilingual } from "../i18n";
import { PortalError, PortalStatus } from "./PortalScreens";
import {
  addressPath,
  portalHomeRedirect,
  resolvePortalView,
  retryIamSession,
  signOutOfConsole,
  type PortalAuthState,
} from "./portal";

export interface PortalGate {
  admin: boolean;
  userName?: string;
  signOut: () => void;
  // What is shown in place of the console until the server session lets the page through.
  screen?: ReactNode;
}

const signOut = () => void signOutOfConsole(addressPath(window.location));

// The portal's say over the page; undefined in a console that is not behind the portal.
export function usePortalGate(iamState: PortalAuthState | undefined, zh: boolean): PortalGate | undefined {
  const [state, setState] = useState(iamState);
  const redirected = useRef(false);
  const view = state && resolvePortalView(state, window.location.pathname);

  useEffect(() => {
    if (iamState) setState(iamState);
  }, [iamState]);

  useEffect(() => {
    const target = view && portalHomeRedirect(view);
    if (!target || redirected.current) return;
    redirected.current = true;
    window.location.replace(target);
  }, [view]);

  if (!state || !view) return undefined;
  const retry = () => {
    setState({ status: "loading" });
    void retryIamSession().then((next) => {
      if (next) setState(next);
    });
  };
  const t = bilingual(zh);
  const userName = state.status === "authenticated" ? state.userName : undefined;
  switch (view.kind) {
    case "error":
      return { admin: false, userName, signOut, screen: <PortalError zh={zh} reason={view.reason} onRetry={retry} /> };
    case "pending":
      return { admin: false, userName, signOut, screen: <PortalStatus message={t("正在确认登录状态…", "Confirming your session…")} /> };
    case "home":
      return {
        admin: false,
        userName,
        signOut,
        screen: (
          <PortalStatus
            message={t(
              "当前账号没有管理后台权限，正在返回控制台…",
              "This account has no admin access. Returning to the console…",
            )}
          />
        ),
      };
    default:
      return { admin: view.kind === "admin", userName, signOut };
  }
}
