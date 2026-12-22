import { useEffect, useRef, useState } from "react";
import { Copy as CopyIcon, Eye, EyeOff } from "lucide-react";
import { registryBrowseApi } from "../registryApi";
import { copyText } from "../../utils/clipboard";
import { bilingual } from "../i18n";
import "./RegistryPassword.css";

// A registry's password on its detail page: masked until asked for, read from the Gateway only then.
export function RegistryPassword({
  registryID,
  zh,
}: {
  registryID: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const [password, setPassword] = useState<string | null>(null);
  const [passwordStatus, setPasswordStatus] = useState("");
  const [passwordLoading, setPasswordLoading] = useState(false);
  const passwordRequest = useRef<AbortController | null>(null);
  useEffect(() => {
    setPassword(null);
    setPasswordStatus("");
    setPasswordLoading(false);
    return () => passwordRequest.current?.abort();
  }, [registryID]);
  const revealPassword = async () => {
    if (password !== null) {
      setPassword(null);
      setPasswordStatus("");
      return;
    }
    setPasswordLoading(true);
    const controller = new AbortController();
    passwordRequest.current = controller;
    try {
      const result = await registryBrowseApi.password(registryID, controller.signal);
      if (!controller.signal.aborted) {
        setPassword(result.password);
        setPasswordStatus("");
      }
    } catch {
      if (!controller.signal.aborted) setPasswordStatus(t("无法读取密码", "Unable to read password"));
    } finally {
      if (!controller.signal.aborted) setPasswordLoading(false);
    }
  };
  const toggleLabel = password !== null ? t("隐藏密码", "Hide password") : t("显示密码", "Show password");
  const copyLabel = t("复制密码", "Copy password");
  return (
    <>
      <div className="registry-password-row">
        <strong>{password ?? "••••••••"}</strong>
        <div className="registry-password-actions">
          <button type="button" className="registry-password-button" disabled={passwordLoading}
            onClick={() => void revealPassword()} aria-label={toggleLabel} title={toggleLabel}>
            {password !== null ? <EyeOff size={16} /> : <Eye size={16} />}
          </button>
          {password !== null && (
            <button type="button" className="registry-password-button" aria-label={copyLabel} title={copyLabel}
              onClick={() => void copyText(password)
                .then((ok) => setPasswordStatus(ok ? t("已复制", "Copied") : t("复制失败", "Copy failed")))
                .catch(() => setPasswordStatus(t("复制失败", "Copy failed")))}>
              <CopyIcon size={16} />
            </button>
          )}
        </div>
      </div>
      {passwordStatus && <span role="status">{passwordStatus}</span>}
    </>
  );
}
