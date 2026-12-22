import type { InputHTMLAttributes } from "react";

type StorageTextFieldProps = Omit<InputHTMLAttributes<HTMLInputElement>, "onChange"> & {
  label: string;
  hint?: string;
  value: string;
  onChange: (value: string) => void;
};

// One text field of a storage class's connection form; the other props are the input's own.
export function StorageTextField({ label, hint, onChange, ...input }: StorageTextFieldProps) {
  return (
    <label>
      {label}
      <input {...input} onChange={(event) => onChange(event.target.value)} />
      {hint && <span className="muted">{hint}</span>}
    </label>
  );
}
