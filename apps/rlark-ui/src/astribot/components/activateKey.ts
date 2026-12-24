import type { KeyboardEvent } from "react";

// The keys of an element that is a button only by its role: Enter and Space do what a click does.
export function onActivateKey<T extends Element>(action: (event: KeyboardEvent<T>) => void) {
  return (event: KeyboardEvent<T>) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      action(event);
    }
  };
}
