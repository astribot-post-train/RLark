type Props = {
  message: string;
  className?: string;
  // Keeps the usual distance to what follows, where the container gives none.
  spaced?: boolean;
  // "status" for a failed poll, which must not interrupt a screen reader each time.
  role?: "alert" | "status";
  retry?: { label: string; onRetry: () => void };
};

// What failed; nothing is shown while message is empty.
export function ErrorNotice({ message, className = "", spaced, role = "alert", retry }: Props) {
  if (!message) return null;
  return (
    <div
      className={`cert-error ${className}`.trim()}
      role={role}
      style={spaced ? { marginBottom: 12 } : undefined}
    >
      {retry ? (
        <>
          <span>{message}</span>
          <button type="button" className="secondary-button" onClick={retry.onRetry}>
            {retry.label}
          </button>
        </>
      ) : (
        message
      )}
    </div>
  );
}
