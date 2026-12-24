import { HardDrive } from "lucide-react";

// The line over the title of every storage page.
export function StorageEyebrow({ text }: { text: string }) {
  return (
    <span className="eyebrow">
      <HardDrive size={13} />
      {text}
    </span>
  );
}
