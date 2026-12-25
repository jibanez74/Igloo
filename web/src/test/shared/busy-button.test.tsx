import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import BusyButton from "@/components/shared/BusyButton";
import { expectNoClass } from "../helpers/dom";

describe("BusyButton", () => {
  it("keeps focus and says what is happening while busy", async () => {
    const user = userEvent.setup();
    const onClick = vi.fn();
    const view = (busy: boolean) => (
      <BusyButton busy={busy} busyLabel="Deleting..." onClick={onClick}>Delete</BusyButton>
    );
    const { rerender } = render(view(false));
    // There before the text is, or a screen reader misses it.
    const region = screen.getByRole("status");
    expect(region).toBeEmptyDOMElement();
    await user.click(screen.getByRole("button", { name: "Delete" }));

    rerender(view(true));
    const button = screen.getByRole("button", { name: "Deleting..." });
    expect(button).toHaveFocus();
    expect(button).toBeEnabled();
    expect(button).toHaveAttribute("aria-disabled", "true");
    // Busy, but with its label at full contrast.
    expect(button).toHaveClass("cursor-progress", "opacity-100");
    expectNoClass(button, "opacity-70");
    expect(region).toHaveTextContent("Deleting...");
    await user.click(button);
    await user.keyboard("{Enter} ");
    expect(onClick).toHaveBeenCalledOnce();

    rerender(view(false));
    expect(region).toBeEmptyDOMElement();
    expect(screen.getByRole("button", { name: "Delete" })).toHaveFocus();
  });

  it("stays focusable while busy even when its form would disable it", () => {
    render(<BusyButton busy busyLabel="Saving..." disabled>Save</BusyButton>);

    expect(screen.getByRole("button", { name: "Saving..." })).toBeEnabled();
  });

  it("does not submit its form again while busy", async () => {
    const onSubmit = vi.fn();
    render(
      <form onSubmit={onSubmit}>
        <BusyButton type="submit" busy busyLabel="Saving...">Save</BusyButton>
      </form>,
    );

    await userEvent.setup().click(screen.getByRole("button", { name: "Saving..." }));
    expect(onSubmit).not.toHaveBeenCalled();
  });
});
