import { useEffect, type CSSProperties } from "react";
import { bilingual } from "../i18n";
import { withWebBase } from "../lib/webBase";
import { addressPath, returnToPortal } from "./portal";

const screenStyle: CSSProperties = {
  display: "grid",
  placeItems: "center",
  alignContent: "center",
  gap: 16,
  minHeight: "100vh",
  padding: 24,
  background: "var(--bg)",
  color: "var(--text)",
  font: '500 15px/1.5 Inter, "Noto Sans SC", system-ui, sans-serif',
  textAlign: "center",
};

export function PortalStatus({ message }: { message: string }) {
  return (
    <div className="portal-status" role="status" style={screenStyle}>
      <span>{message}</span>
    </div>
  );
}

// Shown when the session ended while the page was open: it leaves for /login and comes back to this address.
export function PortalDeparture({ zh }: { zh: boolean }) {
  useEffect(() => {
    void returnToPortal(addressPath(window.location));
  }, []);
  return <PortalStatus message={bilingual(zh)("正在前往统一登录…", "Redirecting to sign in…")} />;
}

export function PortalError({ zh, reason, onRetry }: { zh: boolean; reason: string; onRetry: () => void }) {
  const t = bilingual(zh);
  return (
    <div className="portal-status portal-status-error" role="alert" data-reason={reason} style={screenStyle}>
      <h2>{t("无法确认登录状态", "Unable to confirm your session")}</h2>
      <p>
        {t(
          "统一登录服务暂时不可用，请重试或前往统一登录页。",
          "The unified sign-in service is unavailable. Retry, or open the sign-in page.",
        )}
      </p>
      <div style={{ display: "flex", gap: 12, alignItems: "center" }}>
        <button type="button" className="primary-button" onClick={onRetry}>{t("重试", "Retry")}</button>
        <a href={withWebBase("/login")}>{t("前往统一登录", "Open unified sign-in")}</a>
      </div>
    </div>
  );
}
