import { lazy, Suspense } from "react";
import { withWebBase } from "../lib/webBase";
import { iamText as text } from "./i18n";
import { iamPortalEnabled } from "./portal";
import type { LoginForm } from "./useStandaloneSignIn";

const IAMStandaloneLogin = lazy(() => import("./IAMStandaloneLogin"));

export function IAMPortalSession({ zh, onRetry }: { zh: boolean; onRetry: () => void }) {
  return (
    <div className="iam-state iam-portal-state" role="alert">
      <p>{text(zh, "sessionUnconfirmed")}</p>
      <button type="button" onClick={onRetry}>{text(zh, "retry")}</button>
      <a href={withWebBase("/login")}>{text(zh, "openUnifiedSignIn")}</a>
    </div>
  );
}

export function IAMLogin({ zh, login, onRetry }: { zh: boolean; login: LoginForm; onRetry: () => void }) {
  // The published console signs in at /login; the form belongs to standalone/dev builds and is loaded there alone.
  if (iamPortalEnabled()) return <IAMPortalSession zh={zh} onRetry={onRetry} />;
  return (
    <Suspense fallback={<div className="iam-state" role="status">{text(zh, "loading")}</div>}>
      <IAMStandaloneLogin zh={zh} login={login} />
    </Suspense>
  );
}
