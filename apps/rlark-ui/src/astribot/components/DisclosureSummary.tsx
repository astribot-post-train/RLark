import type { ReactNode } from "react";
import { ChevronDown } from "lucide-react";

export function DisclosureSummary({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <summary>
      <span>{title}</span>
      {children}
      <ChevronDown className="astribot-disclosure-chevron" size={15} aria-hidden="true" />
    </summary>
  );
}
