import { toast } from "sonner";
import { apiErrorMessage } from "@/lib/is-api-failure";
import type { ApiFailureType } from "@/types/api";

export function showCreated(itemName: string, description?: string) {
  toast.success(`${itemName} created`, description ? { description } : undefined);
}

export function showUpdated(itemName: string, description?: string) {
  toast.success(`${itemName} updated`, description ? { description } : undefined);
}

export function showDeleted(itemName: string, description?: string) {
  toast.success(`${itemName} deleted`, description ? { description } : undefined);
}

export function showAdded(itemName: string, target?: string, description?: string) {
  const message = target ? `${itemName} added ${target}` : `${itemName} added`;
  toast.success(message, description ? { description } : undefined);
}

export function showRemoved(itemName: string, target?: string, description?: string) {
  const message = target ? `${itemName} removed ${target}` : `${itemName} removed`;
  toast.success(message, description ? { description } : undefined);
}

export function showSuccess(message: string, description?: string) {
  toast.success(message, description ? { description } : undefined);
}

/** Pass the envelope, not its message: only a server-worded 4xx is shown. */
export function showActionFailed(action: string, failure?: string | ApiFailureType) {
  const description = typeof failure === "string" ? failure : apiErrorMessage(failure, "");
  toast.error(`Failed to ${action}`, description ? { description } : undefined);
}

export function showValidationError(message: string) {
  toast.error("Validation error", { description: message });
}

export function showError(message: string, description?: string) {
  toast.error(message, description ? { description } : undefined);
}

export function showInfo(message: string, description?: string) {
  toast.info(message, description ? { description } : undefined);
}
