export function StatusPill({ tone, children }: { tone: string; children: string }) {
  return (
    <span className={`status ${tone}`}>
      <i />
      {children}
    </span>
  );
}
