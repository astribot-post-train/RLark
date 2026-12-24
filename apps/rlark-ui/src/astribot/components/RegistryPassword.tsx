import { useEffect, useRef, useState } from "react";
import { Copy as CopyIcon, Eye, EyeOff } from "lucide-react";
import { registryBrowseApi } from "../registryApi";
import { copyText } from "../../utils/clipboard";
import { bilingual } from "../i18n";
import "./RegistryPassword.css";

// The password once it is asked for, and what became of the last press; another registry starts masked again.
function useRegistryPassword(registryID: string, zh: boolean) {
  const [password, setPassword] = useState<string | null>(null);
  const [status, setStatus] = useState("");
  const [loading, setLoading] = useState(false);
  const request = useRef<AbortController | null>(null);
  useEffect(() => {
    setPassword(null);
    setStatus("");
    setLoading(false);
    return () => request.current?.abort();
  }, [registryID]);
  const toggle = async () => {
    if (password !== null) {
      setPassword(null);
      setStatus("");
      return;
    }
    setLoading(true);
    const controller = new AbortController();
    request.current = controller;
    try {
      const result = await registryBrowseApi.password(registryID, controller.signal);
      if (!controller.signal.aborted) {
        setPassword(result.password);
        setStatus("");
      }
    } catch {
      if (!controller.signal.aborted) setStatus(bilingual(zh)("无法读取密码", "Unable to read password"));
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  };
  return { password, status, setStatus, loading, toggle };
}

// A registry's password on its detail page: masked until asked for, read from the Gateway only then.
export function RegistryPassword({ registryID, zh }: { registryID: string; zh: boolean }) {
  const t = bilingual(zh);
  const { password, status, setStatus, loading, toggle } = useRegistryPassword(registryID, zh);
  const toggleLabel = password !== null ? t("隐藏密码", "Hide password") : t("显示密码", "Show password");
  const copyLabel = t("复制密码", "Copy password");
  return (
    <>
      <div className="registry-password-row">
        <strong>{password ?? "••••••••"}</strong>
        <div className="registry-password-actions">
          <button type="button" className="registry-password-button" disabled={loading}
            onClick={() => void toggle()} aria-label={toggleLabel} title={toggleLabel}>
            {password !== null ? <EyeOff size={16} /> : <Eye size={16} />}
          </button>
          {password !== null && (
            <button type="button" className="registry-password-button" aria-label={copyLabel} title={copyLabel}
              onClick={() => void copyText(password)
                .then((ok) => setStatus(ok ? t("已复制", "Copied") : t("复制失败", "Copy failed")))}>
              <CopyIcon size={16} />
            </button>
          )}
        </div>
      </div>
      {status && <span role="status">{status}</span>}
    </>
  );
}
