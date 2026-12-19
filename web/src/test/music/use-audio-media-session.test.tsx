import { act, cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useAudioMediaSession } from "@/hooks/useAudioMediaSession";
import { AUDIO_SEEK_STEP_SECONDS } from "@/lib/constants";
import { mockMediaSession, restoreMediaSession, type MockMediaSession } from "../helpers/dom";

type Options = Parameters<typeof useAudioMediaSession>[0];

function Harness(options: Options) {
  useAudioMediaSession(options);
  return null;
}

// The OS controls' handlers, as the hook last registered them.
function actionHandler(mediaSession: MockMediaSession, action: MediaSessionAction) {
  const handler = mediaSession.setActionHandler.mock.calls
    .filter(([name]) => name === action)
    .at(-1)?.[1] as ((details: MediaSessionActionDetails) => void) | null | undefined;
  if (!handler) throw new Error(`no ${action} handler registered`);

  return (details: Omit<MediaSessionActionDetails, "action"> = {}) =>
    act(() => handler({ action, ...details }));
}

function renderSession({
  audio = { currentTime: 30, pause: vi.fn() },
}: { audio?: Partial<HTMLAudioElement> | null } = {}) {
  const mediaSession = mockMediaSession();
  const callbacks = {
    onStop: vi.fn(),
    onPrevious: vi.fn(),
    onNext: vi.fn(),
    onSeekBy: vi.fn(),
  };
  render(
    <Harness
      audioRef={{ current: audio as HTMLAudioElement | null }}
      currentTrackId={42}
      trackTitle="Alabaster"
      albumTitle="Blue Record"
      albumCover={null}
      musicianName="The Band"
      isPlaying
      {...callbacks}
    />,
  );

  return { mediaSession, audio, callbacks };
}

describe("useAudioMediaSession action handlers", () => {
  afterEach(() => {
    // Unmount first, so the hook's release still finds the session.
    cleanup();
    restoreMediaSession();
  });

  it("pauses the audio element on pause", () => {
    const { mediaSession, audio } = renderSession();

    actionHandler(mediaSession, "pause")();

    expect(audio?.pause).toHaveBeenCalledOnce();
  });

  it.each([
    ["stop", "onStop"],
    ["nexttrack", "onNext"],
  ] as const)("hands %s to %s", (action, callback) => {
    const { mediaSession, callbacks } = renderSession();

    actionHandler(mediaSession, action)();

    expect(callbacks[callback]).toHaveBeenCalledOnce();
    expect(callbacks.onSeekBy).not.toHaveBeenCalled();
  });

  it.each([
    ["seekforward", {}, AUDIO_SEEK_STEP_SECONDS],
    ["seekforward", { seekOffset: 30 }, 30],
    ["seekbackward", {}, -AUDIO_SEEK_STEP_SECONDS],
    ["seekbackward", { seekOffset: 30 }, -30],
  ] as const)("seeks by the offset on %s %j", (action, details, offset) => {
    const { mediaSession, callbacks } = renderSession();

    actionHandler(mediaSession, action)(details);

    expect(callbacks.onSeekBy).toHaveBeenCalledExactlyOnceWith(offset);
  });

  it("moves the audio to the requested time on seekto", () => {
    const { mediaSession, audio } = renderSession();
    const seekTo = actionHandler(mediaSession, "seekto");

    seekTo({ seekTime: 0 });
    expect(audio?.currentTime).toBe(0);

    seekTo({ seekTime: 95.5 });
    expect(audio?.currentTime).toBe(95.5);

    seekTo({});
    expect(audio?.currentTime).toBe(95.5);
  });

  it("ignores seekto without an audio element", () => {
    const { mediaSession } = renderSession({ audio: null });

    expect(() => actionHandler(mediaSession, "seekto")({ seekTime: 10 })).not.toThrow();
  });
});
