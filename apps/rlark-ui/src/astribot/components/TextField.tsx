import type { InputHTMLAttributes } from "react";

type TextFieldProps = Omit<InputHTMLAttributes<HTMLInputElement>, "onChange"> & {
  label: string;
  hint?: string;
  // The label's class; the form styles one without.
  className?: string;
  value: string;
  onChange: (value: string) => void;
};

// A form's text field: its label, its input and a hint; the other props are the input's own.
export function TextField({ label, hint, className, onChange, ...input }: TextFieldProps) {
  return (
    <label className={className}>
      {label}
      <input {...input} onChange={(event) => onChange(event.target.value)} />
      {hint && <span className="muted">{hint}</span>}
    </label>
  );
}
