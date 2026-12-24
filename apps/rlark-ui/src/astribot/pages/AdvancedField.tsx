import type { ReactNode } from "react";

// A control tied to its label, its help and, while there is one, its problem.
export function AdvancedField({
  id,
  label,
  help,
  problem,
  className,
  children,
}: {
  id: string;
  label: string;
  help: string;
  problem?: string;
  className?: string;
  children: (tied: { id: string; "aria-describedby": string }) => ReactNode;
}) {
  const helpID = `${id}-help`;
  const errorID = `${id}-error`;
  return (
    <div className={`join-advanced-field${className ? ` ${className}` : ""}`}>
      <label htmlFor={id}>{label}</label>
      {children({ id, "aria-describedby": problem ? `${helpID} ${errorID}` : helpID })}
      <small id={helpID}>{help}</small>
      {problem && (
        <small className="join-advanced-error" id={errorID} role="alert">
          {problem}
        </small>
      )}
    </div>
  );
}
