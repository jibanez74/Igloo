import { onlineManager } from "@tanstack/react-query";
import { onTestFinished } from "vitest";

/** TanStack Query holds every request from here on, until `setOnline(true)`. */
export function goOffline() {
  onTestFinished(() => onlineManager.setOnline(true));
  onlineManager.setOnline(false);
}
