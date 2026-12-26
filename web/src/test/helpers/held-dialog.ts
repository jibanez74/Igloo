import { within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { expect } from "vitest";

/**
 * The design system's rule (§1.6) for a dialog whose request runs: nothing
 * closes it, what sent the request keeps focus, and the wait is announced.
 * It presses the button once more, so check afterwards that one request went.
 */
export async function expectDialogHeld(
  user: UserEvent,
  dialog: HTMLElement,
  busyLabel: string,
  { focus }: { focus?: HTMLElement } = {},
) {
  const button = await within(dialog).findByRole("button", { name: busyLabel });
  expect(focus ?? button).toHaveFocus();
  // `disabled` would drop the focus to the page body in a real browser.
  expect(button).toBeEnabled();
  expect(button).toHaveAttribute("aria-disabled", "true");
  expect(
    within(dialog).getAllByRole("status").map(region => region.textContent),
  ).toContain(busyLabel);

  const closers = within(dialog).queryAllByRole("button", { name: /^(Cancel|Close)$/ });
  expect(closers).not.toHaveLength(0);
  for (const closer of closers) expect(closer).toBeDisabled();

  await user.keyboard("{Escape}");
  await user.click(button);
  expect(dialog).toBeInTheDocument();
  expect(dialog).toHaveAttribute("data-state", "open");
}

/** After a refusal: the dialog waits for another try, and focus never left. */
export async function expectDialogReleased(
  dialog: HTMLElement,
  label: string,
  { focus }: { focus?: HTMLElement } = {},
) {
  const button = await within(dialog).findByRole("button", { name: label });
  expect(dialog).toHaveAttribute("data-state", "open");
  expect(button).toBeEnabled();
  expect(button).not.toHaveAttribute("aria-disabled", "true");
  expect(focus ?? button).toHaveFocus();
  for (const closer of within(dialog).queryAllByRole("button", { name: /^(Cancel|Close)$/ })) {
    expect(closer).toBeEnabled();
  }
}
