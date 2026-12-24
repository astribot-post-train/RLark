import type { ComponentProps } from "react";

export type Option<T> = [value: T, text: string];

type Props<T extends string> = Omit<ComponentProps<"select">, "value" | "onChange" | "children"> & {
  value: T;
  options: Option<T>[];
  onChange: (value: T) => void;
};

export function OptionSelect<T extends string>({ options, onChange, ...select }: Props<T>) {
  return (
    <select {...select} onChange={(event) => onChange(event.target.value as T)}>
      {options.map(([value, text]) => (
        <option key={value} value={value}>
          {text}
        </option>
      ))}
    </select>
  );
}
