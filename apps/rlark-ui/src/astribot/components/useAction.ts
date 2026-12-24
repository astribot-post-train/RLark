import { useState } from "react";

// Work a form or a panel starts: run marks it pending, clears the last failure, waits for work and keeps its failure's
// message. errorText words the failure where its own message does not do.
export function useAction(errorText = (reason: unknown) => (reason as Error).message) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const run = async (work: () => Promise<unknown>) => {
    setPending(true);
    setError("");
    try {
      await work();
    } catch (reason) {
      setError(errorText(reason));
    } finally {
      setPending(false);
    }
  };
  return { pending, error, setError, run };
}
