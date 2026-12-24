import type { InputHTMLAttributes, RefObject } from "react";

type TextFieldProps = InputHTMLAttributes<HTMLInputElement> & {
  label: string;
  hint?: string;
  // The label's own; the other props are the input's.
  className?: string;
  inputRef?: RefObject<HTMLInputElement | null>;
};

// One text field of a form: its label, the input and what to enter. children is a note in the form's own style.
export function TextField({ label, hint, className, inputRef, children, ...input }: TextFieldProps) {
  return (
    <label className={className}>
      {label}
      <input {...input} ref={inputRef} />
      {hint && <small>{hint}</small>}
      {children}
    </label>
  );
}
