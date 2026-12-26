import { useRef, useState } from "react";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import ConfirmDialog from "@/components/shared/ConfirmDialog";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";

function ConfirmDialogHarness({
  onConfirm,
  pending = false,
}: {
  onConfirm: () => void;
  pending?: boolean;
}) {
  const [open, setOpen] = useState(true);
  const openerRef = useRef<HTMLButtonElement | null>(null);

  return (
    <>
      <button ref={openerRef} type="button">
        Open menu
      </button>
      <ConfirmDialog
        open={open}
        onOpenChange={setOpen}
        title="Delete item"
        description="This cannot be undone."
        confirmLabel="Delete"
        pendingLabel="Deleting..."
        pending={pending}
        restoreFocusRef={openerRef}
        onConfirm={onConfirm}
      />
    </>
  );
}

describe("ConfirmDialog", () => {
  it("does not close automatically when confirm is clicked", async () => {
    const onConfirm = vi.fn();
    const user = userEvent.setup();

    render(<ConfirmDialogHarness onConfirm={onConfirm} />);

    await user.click(screen.getByRole("button", { name: "Delete" }));

    expect(onConfirm).toHaveBeenCalledTimes(1);
    expect(
      screen.getByRole("alertdialog", { name: "Delete item" }),
    ).toBeInTheDocument();
  });

  it("restores focus to the supplied opener when canceled", async () => {
    const user = userEvent.setup();

    render(<ConfirmDialogHarness onConfirm={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "Cancel" }));

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Open menu" })).toHaveFocus();
    });
  });

  it("holds the reader's place while pending, and gives it back after a refusal", async () => {
    const onConfirm = vi.fn();
    const user = userEvent.setup();
    const { rerender } = render(<ConfirmDialogHarness onConfirm={onConfirm} />);
    const dialog = screen.getByRole("alertdialog", { name: "Delete item" });
    await user.click(screen.getByRole("button", { name: "Delete" }));

    rerender(<ConfirmDialogHarness onConfirm={onConfirm} pending />);
    await expectDialogHeld(user, dialog, "Deleting...");
    expect(onConfirm).toHaveBeenCalledOnce();

    rerender(<ConfirmDialogHarness onConfirm={onConfirm} />);
    await expectDialogReleased(dialog, "Delete");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
  });
});
