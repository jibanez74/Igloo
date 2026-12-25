import { useRef, useState } from "react";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import ResumeDialog from "@/components/playback/ResumeDialog";

function ResumeDialogHarness({
  onResume,
  onStartFromBeginning,
}: {
  onResume: () => void;
  onStartFromBeginning: () => void;
}) {
  const [open, setOpen] = useState(true);
  const playerRef = useRef<HTMLDivElement | null>(null);

  return (
    <>
      <div ref={playerRef} role="region" aria-label="Video player" tabIndex={-1} />
      <ResumeDialog
        open={open}
        resumeTargetSec={125}
        pending={false}
        restoreFocusRef={playerRef}
        onResume={() => {
          onResume();
          setOpen(false);
        }}
        onStartFromBeginning={() => {
          onStartFromBeginning();
          setOpen(false);
        }}
      />
    </>
  );
}

describe("ResumeDialog", () => {
  it("starts focus on Resume and restores focus to the player after choosing", async () => {
    const onResume = vi.fn();
    const onStartFromBeginning = vi.fn();
    const user = userEvent.setup();

    render(
      <ResumeDialogHarness
        onResume={onResume}
        onStartFromBeginning={onStartFromBeginning}
      />,
    );

    const resumeButton = screen.getByRole("button", { name: "Resume" });

    await waitFor(() => {
      expect(resumeButton).toHaveFocus();
    });
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveClass(
      "bg-card",
      "shadow-floating",
      "motion-reduce:animate-none",
    );
    expect(dialog).not.toHaveClass("shadow-lg");

    await user.click(resumeButton);

    expect(onResume).toHaveBeenCalledTimes(1);
    expect(onStartFromBeginning).not.toHaveBeenCalled();

    await waitFor(() => {
      expect(screen.getByRole("region", { name: "Video player" })).toHaveFocus();
    });
  });

  // Opened mid-media, the alternative to resuming is the page's own start,
  // and choosing it keeps the saved progress.
  it("offers playing from a mid-media start instead of starting over", async () => {
    const onPlayFrom = vi.fn();
    const onStartFromBeginning = vi.fn();
    const user = userEvent.setup();
    render(
      <ResumeDialog
        open
        resumeTargetSec={1200}
        playFromSec={600}
        pending={false}
        onResume={vi.fn()}
        onStartFromBeginning={onStartFromBeginning}
        onPlayFrom={onPlayFrom}
      />,
    );

    expect(
      screen.getByText("Resume from 20:00 or play from 10:00."),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Start from beginning" }),
    ).toBeNull();

    await user.click(screen.getByRole("button", { name: "Play from 10:00" }));

    expect(onPlayFrom).toHaveBeenCalledOnce();
    expect(onStartFromBeginning).not.toHaveBeenCalled();
  });

  it("disables both choices while an action is pending", () => {
    render(
      <ResumeDialog
        open
        resumeTargetSec={125}
        pending
        onResume={vi.fn()}
        onStartFromBeginning={vi.fn()}
      />,
    );

    expect(screen.getByRole("button", { name: "Resume" })).toBeDisabled();
    // Focusable: it is the button that was pressed.
    const clearing = screen.getByRole("button", { name: "Clearing progress..." });
    expect(clearing).toBeEnabled();
    expect(clearing).toHaveAttribute("aria-disabled", "true");
  });
});
