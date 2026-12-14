import { useState } from "react";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

// A closed menu focuses its trigger from a timer once it has unmounted. When
// one of its items opened a dialog, that focus would leave the dialog and its
// focus trap would pull it back.

const flushFocusReturn = () =>
  act(() => new Promise(resolve => setTimeout(resolve, 0)));

function MenuOpeningADialog() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger>More options</DropdownMenuTrigger>
        <DropdownMenuContent>
          <DropdownMenuItem onSelect={() => setOpen(true)}>Edit</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent>
          <DialogTitle>Edit Movie</DialogTitle>
          <DialogDescription>Change the details.</DialogDescription>
          <input aria-label="Title" defaultValue="Alien" />
        </DialogContent>
      </Dialog>
    </>
  );
}

function MenuInsideADialog({ portalIntoDialog }: { portalIntoDialog: boolean }) {
  const [dialogContent, setDialogContent] = useState<HTMLDivElement | null>(null);
  return (
    <Dialog open>
      <DialogContent ref={setDialogContent}>
        <DialogTitle>Now Playing</DialogTitle>
        <DialogDescription>The current track.</DialogDescription>
        <DropdownMenu>
          <DropdownMenuTrigger>Track actions</DropdownMenuTrigger>
          <DropdownMenuContent container={portalIntoDialog ? dialogContent : undefined}>
            <DropdownMenuItem>Go to Album</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </DialogContent>
    </Dialog>
  );
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe("a dropdown menu closing", () => {
  it("leaves focus in a dialog one of its items opened", async () => {
    const user = userEvent.setup();
    render(<MenuOpeningADialog />);
    const trigger = screen.getByRole("button", { name: "More options" });
    await user.click(trigger);
    const menu = await screen.findByRole("menu");
    const focusTrigger = vi.spyOn(trigger, "focus");

    await user.click(within(menu).getByRole("menuitem", { name: "Edit" }));
    const field = await screen.findByRole("textbox", { name: "Title" });
    await waitFor(() => expect(field).toHaveFocus());
    await waitFor(() => expect(menu).not.toBeInTheDocument());
    await flushFocusReturn();

    expect(focusTrigger).not.toHaveBeenCalled();
    expect(field).toHaveFocus();
  });

  it("gives focus back to its trigger when Escape closes it", async () => {
    const user = userEvent.setup();
    render(<MenuOpeningADialog />);
    const trigger = screen.getByRole("button", { name: "More options" });
    await user.click(trigger);
    const menu = await screen.findByRole("menu");

    await user.keyboard("{Escape}");
    await waitFor(() => expect(menu).not.toBeInTheDocument());
    await flushFocusReturn();

    expect(trigger).toHaveFocus();
  });

  it.each([
    ["portaled to the page", false],
    ["portaled into the dialog", true],
  ])("inside a dialog, %s, gives focus back to its trigger", async (_, portalIntoDialog) => {
    const user = userEvent.setup();
    render(<MenuInsideADialog portalIntoDialog={portalIntoDialog} />);
    const trigger = screen.getByRole("button", { name: "Track actions" });
    await user.click(trigger);
    const menu = await screen.findByRole("menu");

    await user.keyboard("{Escape}");
    await waitFor(() => expect(menu).not.toBeInTheDocument());
    await flushFocusReturn();

    expect(trigger).toHaveFocus();
  });

  it("lets a caller's own focus return run first and win", async () => {
    const user = userEvent.setup();
    const onCloseAutoFocus = vi.fn((event: Event) => {
      event.preventDefault();
      screen.getByRole("heading", { name: "Playlist" }).focus();
    });
    render(
      <>
        <h2 tabIndex={-1}>Playlist</h2>
        <DropdownMenu>
          <DropdownMenuTrigger>Movie actions</DropdownMenuTrigger>
          <DropdownMenuContent onCloseAutoFocus={onCloseAutoFocus}>
            <DropdownMenuItem>Remove from Playlist</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </>,
    );
    await user.click(screen.getByRole("button", { name: "Movie actions" }));
    const menu = await screen.findByRole("menu");

    await user.click(within(menu).getByRole("menuitem", { name: "Remove from Playlist" }));
    await waitFor(() => expect(menu).not.toBeInTheDocument());
    await flushFocusReturn();

    expect(onCloseAutoFocus).toHaveBeenCalledOnce();
    expect(screen.getByRole("heading", { name: "Playlist" })).toHaveFocus();
  });
});
