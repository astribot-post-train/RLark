import type { InputHTMLAttributes, RefObject } from "react";

type TextFieldProps = InputHTMLAttributes<HTMLInputElement> & {
  label: string;
  hint?: string;
  // The label's own; the other props are the input's.
  className?: string;
  inputRef?: RefObject<HTMLInputElement | null>;
};

// One text field of a join form: its label, the input and what to enter.
export function TextField({ label, hint, className, inputRef, ...input }: TextFieldProps) {
  return (
    <label className={className}>
      {label}
      <input {...input} ref={inputRef} />
      {hint && <small>{hint}</small>}
    </label>
  );
}
