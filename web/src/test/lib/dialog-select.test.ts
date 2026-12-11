import { afterEach, describe, expect, it, vi } from "vitest";
import { preventDialogDismissIfRadixSelectContent } from "@/lib/dialog-select";

// A Select's list is portalled outside the dialog, so a press on it reads as
// a press outside the dialog, which would close it.
function outsideEvent(target: EventTarget | null) {
  const originalEvent = new Event("pointerdown");
  Object.defineProperty(originalEvent, "target", { value: target });
  return { preventDefault: vi.fn(), detail: { originalEvent } };
}

afterEach(() => {
  document.body.replaceChildren();
});

describe("preventDialogDismissIfRadixSelectContent", () => {
  it("keeps the dialog open for a press inside an open Select's list", () => {
    const content = document.createElement("div");
    content.dataset.slot = "select-content";
    const option = document.createElement("div");
    content.append(option);
    document.body.append(content);
    const event = outsideEvent(option);

    preventDialogDismissIfRadixSelectContent(event);

    expect(event.preventDefault).toHaveBeenCalledOnce();
  });

  it("lets any other outside press close the dialog", () => {
    const elsewhere = document.createElement("button");
    document.body.append(elsewhere);

    for (const target of [elsewhere, null, window]) {
      const event = outsideEvent(target);
      preventDialogDismissIfRadixSelectContent(event);
      expect(event.preventDefault).not.toHaveBeenCalled();
    }
  });
});
