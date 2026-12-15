import { SELECT_CONTENT_SLOT_SELECTOR } from "@/lib/constants";

export function preventDialogDismissIfRadixSelectContent(
  event: { preventDefault: () => void; detail: { originalEvent: Event } },
): void {
  const { target } = event.detail.originalEvent;
  if (target instanceof Element && target.closest(SELECT_CONTENT_SLOT_SELECTOR) !== null) {
    event.preventDefault();
  }
}
