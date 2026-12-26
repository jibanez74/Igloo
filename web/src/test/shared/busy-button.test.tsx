import { fireEvent, render, screen } from "@testing-library/react";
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

  // Two presses before React has rendered `busy`, as on a slow device.
  it("sends once for a second press that comes before it is busy", async () => {
    const onClick = vi.fn();
    const onSubmit = vi.fn((event: React.SubmitEvent) => event.preventDefault());
    render(
      <form onSubmit={onSubmit}>
        <BusyButton type="submit" busy={false} busyLabel="Saving..." onClick={onClick}>Save</BusyButton>
      </form>,
    );
    const button = screen.getByRole("button", { name: "Save" });
    fireEvent.click(button);
    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledOnce();
    expect(onSubmit).toHaveBeenCalledOnce();

    // Nothing was sent, such as a form with a missing field: it works again.
    await new Promise(resolve => setTimeout(resolve, 20));
    fireEvent.click(button);
    expect(onSubmit).toHaveBeenCalledTimes(2);
  });

  // The request's own news arrives by a timer that starts at the submit, after
  // the click; a press can land just before it.
  it("sends once for a second press just before the form turns busy", async () => {
    const onSubmit = vi.fn((event: React.SubmitEvent) => {
      event.preventDefault();
      if (onSubmit.mock.calls.length === 1) {
        setTimeout(() => fireEvent.click(screen.getByRole("button")), 0);
      }
    });
    render(
      <form onSubmit={onSubmit}>
        <BusyButton type="submit" busy={false} busyLabel="Saving...">Save</BusyButton>
      </form>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await new Promise(resolve => setTimeout(resolve, 20));
    expect(onSubmit).toHaveBeenCalledOnce();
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
