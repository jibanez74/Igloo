import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useAudioPlaybackKeyboard } from "@/hooks/useAudioPlaybackKeyboard";
import { AUDIO_SEEK_STEP_SECONDS, AUDIO_VOLUME_STEP } from "@/lib/constants";

type HookOptions = Parameters<typeof useAudioPlaybackKeyboard>[0];
type Callbacks = Omit<HookOptions, "audioRef" | "enabled">;

function Harness(options: HookOptions) {
  useAudioPlaybackKeyboard(options);

  return (
    <>
      <div data-audio-player>
        <input type="range" aria-label="Player slider" />
        <button type="button">Player button</button>
      </div>
      <button type="button">Page button</button>
      <input aria-label="Search" />
      <div role="dialog" aria-label="Foreign dialog">
        <span>Dialog text</span>
      </div>
      <div role="dialog" aria-label="Player dialog" data-audio-player>
        <span>Player dialog text</span>
      </div>
    </>
  );
}

function renderHarness({
  enabled = true,
  audio = { volume: 0.5, muted: true } as HTMLAudioElement | null,
} = {}) {
  const callbacks = {
    onTogglePlay: vi.fn(),
    onSeekBy: vi.fn(),
    onNextTrack: vi.fn(),
    onPreviousTrack: vi.fn(),
    onRestart: vi.fn(),
  } satisfies Callbacks;
  const view = render(<Harness audioRef={{ current: audio }} enabled={enabled} {...callbacks} />);
  // Every callback call as [name, ...args], in the order they were made.
  const calls = () =>
    Object.entries(callbacks)
      .flatMap(([name, mock]) =>
        mock.mock.calls.map((args, i) => ({
          order: mock.mock.invocationCallOrder[i],
          call: [name, ...args],
        })),
      )
      .sort((a, b) => a.order - b.order)
      .map(({ call }) => call);

  return { ...view, audio, callbacks, calls };
}

// fireEvent returns false once the handler called preventDefault.
const press = (key: string, init: KeyboardEventInit = {}, target: Element = document.body) =>
  fireEvent.keyDown(target, { key, ...init });

describe("useAudioPlaybackKeyboard", () => {
  it.each([
    [" ", ["onTogglePlay"]],
    ["k", ["onTogglePlay"]],
    ["K", ["onTogglePlay"]],
    ["ArrowLeft", ["onSeekBy", -AUDIO_SEEK_STEP_SECONDS]],
    ["j", ["onSeekBy", -AUDIO_SEEK_STEP_SECONDS]],
    ["J", ["onSeekBy", -AUDIO_SEEK_STEP_SECONDS]],
    ["ArrowRight", ["onSeekBy", AUDIO_SEEK_STEP_SECONDS]],
    ["l", ["onSeekBy", AUDIO_SEEK_STEP_SECONDS]],
    ["L", ["onSeekBy", AUDIO_SEEK_STEP_SECONDS]],
    ["n", ["onNextTrack"]],
    ["N", ["onNextTrack"]],
    ["MediaTrackNext", ["onNextTrack"]],
    ["p", ["onPreviousTrack"]],
    ["P", ["onPreviousTrack"]],
    ["MediaTrackPrevious", ["onPreviousTrack"]],
    ["r", ["onRestart"]],
    ["R", ["onRestart"]],
    ["Home", ["onRestart"]],
    ["0", ["onRestart"]],
  ])("handles %j", (key, call) => {
    const { calls } = renderHarness();

    expect(press(key)).toBe(false);
    expect(calls()).toEqual([call]);
  });

  it("steps the volume within 0..1 and unmutes", () => {
    const { audio } = renderHarness({ audio: { volume: 0.95, muted: true } as HTMLAudioElement });

    expect(press("ArrowUp")).toBe(false);
    expect(audio).toMatchObject({ volume: 1, muted: false });

    audio!.volume = 0.05;
    audio!.muted = true;
    expect(press("ArrowDown")).toBe(false);
    expect(audio).toMatchObject({ volume: 0, muted: false });

    audio!.volume = 0.5;
    press("ArrowDown");
    expect(audio!.volume).toBeCloseTo(0.5 - AUDIO_VOLUME_STEP);

    audio!.volume = 0.5;
    press("ArrowUp");
    expect(audio!.volume).toBeCloseTo(0.5 + AUDIO_VOLUME_STEP);
  });

  it.each(["m", "M"])("toggles mute with %s", key => {
    const { audio } = renderHarness();

    expect(press(key)).toBe(false);
    expect(audio!.muted).toBe(false);
    press(key);
    expect(audio!.muted).toBe(true);
  });

  it("leaves other keys alone", () => {
    const { calls } = renderHarness();

    expect(press("x")).toBe(true);
    expect(press("Enter")).toBe(true);
    expect(calls()).toEqual([]);
  });

  it.each([
    ["disabled", { enabled: false }],
    ["there is no audio element", { audio: null }],
  ])("does nothing when %s", (_name, options) => {
    const { calls } = renderHarness(options);

    expect(press("k")).toBe(true);
    expect(press("m")).toBe(true);
    expect(calls()).toEqual([]);
  });

  it.each(["ctrlKey", "metaKey", "altKey"])("ignores a key pressed with %s", modifier => {
    const { calls, audio } = renderHarness();

    expect(press("k", { [modifier]: true })).toBe(true);
    expect(press("m", { [modifier]: true })).toBe(true);
    expect(calls()).toEqual([]);
    expect(audio!.muted).toBe(true);
  });

  it("ignores keys typed into a text field", () => {
    const { calls } = renderHarness();

    expect(press("k", {}, screen.getByRole("textbox", { name: "Search" }))).toBe(true);
    expect(calls()).toEqual([]);
  });

  it("leaves arrows and Home to the player's slider but keeps its letter shortcuts", () => {
    const { calls } = renderHarness();
    const slider = screen.getByRole("slider", { name: "Player slider" });

    for (const key of ["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home"]) {
      expect(press(key, {}, slider)).toBe(true);
    }
    expect(calls()).toEqual([]);

    expect(press("k", {}, slider)).toBe(false);
    expect(calls()).toEqual([["onTogglePlay"]]);
  });

  it("steps aside inside a foreign dialog but not inside the player's own", () => {
    const { calls } = renderHarness();

    expect(press("k", {}, screen.getByText("Dialog text"))).toBe(true);
    expect(calls()).toEqual([]);

    expect(press("k", {}, screen.getByText("Player dialog text"))).toBe(false);
    expect(calls()).toEqual([["onTogglePlay"]]);
  });

  it("leaves Space, arrows and Home to controls outside the player", () => {
    const { calls } = renderHarness();
    const pageButton = screen.getByRole("button", { name: "Page button" });

    for (const key of [" ", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home"]) {
      expect(press(key, {}, pageButton)).toBe(true);
    }
    expect(calls()).toEqual([]);

    expect(press("n", {}, pageButton)).toBe(false);
    expect(press(" ", {}, screen.getByRole("button", { name: "Player button" }))).toBe(false);
    expect(calls()).toEqual([["onNextTrack"], ["onTogglePlay"]]);
  });

  it("stops listening once unmounted", () => {
    const { calls, unmount } = renderHarness();

    unmount();

    expect(press("k")).toBe(true);
    expect(calls()).toEqual([]);
  });
});
