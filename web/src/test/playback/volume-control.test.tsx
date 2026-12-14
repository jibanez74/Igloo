import { useRef, type RefObject } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import VolumeControl from "@/components/playback/VolumeControl";
import { useVideoPlaybackKeyboard } from "@/hooks/useVideoPlaybackKeyboard";
import { PLAYER_ICON_BUTTON_CLASS } from "@/lib/constants";

const prefersCoarse = vi.hoisted(() => ({ value: false }));
vi.mock("@/hooks/use-coarse-pointer", () => ({
  usePrefersCoarsePointer: () => prefersCoarse.value,
}));

afterEach(() => {
  prefersCoarse.value = false;
});

function renderVolumeControl() {
  const media = document.createElement("audio");
  const mediaRef = { current: media } satisfies RefObject<HTMLAudioElement | null>;

  render(
    <>
      <button type="button">Outside control</button>
      <VolumeControl mediaRef={mediaRef} />
    </>,
  );

  return { media };
}

describe("VolumeControl", () => {
  // Music keeps its level across Stop, so a new track's element can start
  // muted at a level this control never saw unmuted.
  it("unmutes to the level the element was muted at", async () => {
    const user = userEvent.setup();
    const media = document.createElement("audio");
    media.volume = 0.3;
    media.muted = true;
    render(<VolumeControl mediaRef={{ current: media }} variant="expanded" />);

    await user.click(screen.getByRole("button", { name: "Unmute (M)" }));

    expect(media.muted).toBe(false);
    expect(media.volume).toBe(0.3);
  });

  it("keeps the trigger on the shared player chrome recipe (design-system §1.7)", () => {
    renderVolumeControl();

    expect(
      screen.getByRole("button", { name: "Adjust volume" }),
    ).toHaveClass(...PLAYER_ICON_BUTTON_CLASS.split(" "));
  });

  it("opens the minimized panel as a non-modal control group", async () => {
    const user = userEvent.setup();
    renderVolumeControl();

    const trigger = screen.getByRole("button", { name: "Adjust volume" });
    expect(trigger).not.toHaveAttribute("aria-haspopup");

    await user.click(trigger);

    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("group", { name: "Volume controls" })).toBeVisible();
    expect(
      screen.queryByRole("dialog", { name: "Volume controls" }),
    ).not.toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Mute (M)" })).toHaveFocus();
    });
  });

  it("closes the minimized panel on Escape and restores trigger focus", async () => {
    const user = userEvent.setup();
    renderVolumeControl();

    const trigger = screen.getByRole("button", { name: "Adjust volume" });
    await user.click(trigger);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Mute (M)" })).toHaveFocus();
    });

    await user.keyboard("{Escape}");

    await waitFor(() => {
      expect(
        screen.queryByRole("group", { name: "Volume controls" }),
      ).not.toBeInTheDocument();
    });
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger).toHaveFocus();
  });

  it("spends Escape on the open panel, not on the player's fullscreen exit", async () => {
    const onEscape = vi.fn();
    function PlayerWithVolume() {
      const containerRef = useRef<HTMLDivElement | null>(null);
      const videoRef = useRef<HTMLVideoElement | null>(null);
      // Registered first, as the page's shortcuts are: the panel's own
      // listener only arrives when it opens.
      useVideoPlaybackKeyboard({
        containerRef,
        videoRef,
        fullscreenActive: true,
        onEscape,
      });
      return (
        <div ref={containerRef}>
          <video ref={videoRef} />
          <VolumeControl mediaRef={videoRef} />
        </div>
      );
    }
    const user = userEvent.setup();
    render(<PlayerWithVolume />);

    await user.click(screen.getByRole("button", { name: "Adjust volume" }));
    screen.getByRole("slider").focus();
    await user.keyboard("{Escape}");

    await waitFor(() => {
      expect(
        screen.queryByRole("group", { name: "Volume controls" }),
      ).not.toBeInTheDocument();
    });
    expect(onEscape).not.toHaveBeenCalled();

    // With the panel closed, Escape is the player's again.
    await user.keyboard("{Escape}");
    expect(onEscape).toHaveBeenCalledTimes(1);
  });

  it("closes the minimized panel when focus leaves the control", async () => {
    const user = userEvent.setup();
    renderVolumeControl();

    await user.click(screen.getByRole("button", { name: "Adjust volume" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Mute (M)" })).toHaveFocus();
    });

    const outsideButton = screen.getByRole("button", { name: "Outside control" });
    outsideButton.focus();
    fireEvent.focusIn(outsideButton);

    await waitFor(() => {
      expect(
        screen.queryByRole("group", { name: "Volume controls" }),
      ).not.toBeInTheDocument();
    });
  });

  it("syncs volume and mute state from media volumechange events", async () => {
    const user = userEvent.setup();
    const { media } = renderVolumeControl();

    media.volume = 0.42;
    media.muted = true;
    fireEvent(media, new Event("volumechange"));

    await user.click(screen.getByRole("button", { name: "Adjust volume" }));

    expect(screen.getByRole("button", { name: "Unmute (M)" })).toBeVisible();
    expect(screen.getByRole("slider", { name: "Volume" })).toHaveAttribute(
      "aria-valuetext",
      "0% volume",
    );
    expect(screen.getByText("0%")).toBeVisible();
  });

  it("unmutes media with a single grouped state update when the slider changes", async () => {
    const user = userEvent.setup();
    const { media } = renderVolumeControl();

    media.volume = 0.4;
    media.muted = true;
    fireEvent(media, new Event("volumechange"));

    await user.click(screen.getByRole("button", { name: "Adjust volume" }));

    const slider = screen.getByRole("slider", { name: "Volume" });
    fireEvent.change(slider, { target: { value: "0.25" } });

    expect(media.volume).toBe(0.25);
    expect(media.muted).toBe(false);
    expect(slider).toHaveAttribute("aria-valuetext", "25% volume");
    expect(screen.getByRole("button", { name: "Mute (M)" })).toBeVisible();
  });

  // A touch-first device has no keyboard to press them on (design-system §1.7).
  it("drops the M shortcut from the mute button on a touch-first device", async () => {
    prefersCoarse.value = true;
    const user = userEvent.setup();
    const media = document.createElement("audio");

    render(
      <>
        <VolumeControl mediaRef={{ current: media }} variant="expanded" />
        <VolumeControl mediaRef={{ current: media }} />
      </>,
    );
    await user.click(screen.getByRole("button", { name: "Adjust volume" }));

    expect(screen.getAllByRole("button", { name: "Mute" })).toHaveLength(2);

    media.muted = true;
    fireEvent(media, new Event("volumechange"));

    expect(screen.getAllByRole("button", { name: "Unmute" })).toHaveLength(2);
  });
});
