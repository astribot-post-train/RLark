// What clearing a join or a creation took away, step by step; nothing is shown before one was cleared.
export function ClearedSteps({ steps }: { steps: string[] }) {
  if (steps.length === 0) return null;
  return (
    <ol className="provision-cleared">
      {steps.map((step) => (
        <li key={step}>{step}</li>
      ))}
    </ol>
  );
}
