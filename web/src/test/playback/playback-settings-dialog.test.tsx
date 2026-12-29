import { fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { browserCapabilities } from "@/lib/browser-capabilities";
import PlaybackSettingsDialog from "@/components/movies/PlaybackSettingsDialog";
import {
  AUDIO_TRACK_MODE_NOTE,
  AUDIO_TRACK_MODE_NOTE_ID,
  MOVIE_TECHNICAL_DETAILS_KEY,
  PLAYBACK_SETTINGS_SUMMARY_LOADING,
} from "@/lib/constants";
import type { ApiResponseType } from "@/types/api";
import type { MovieTechnicalDetailsResponse, SubtitleType } from "@/types/movies";
import { apiFailure, apiSuccess, stubApi } from "../helpers/api";
import { nullableString, playbackSettings } from "../helpers/fixtures";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import {
  audioStream,
  movieTechnicalDetails,
  subtitleStream,
  videoStream,
} from "../helpers/tech-details";

const prefersCoarse = vi.hoisted(() => ({ value: false }));
vi.mock("@/hooks/use-coarse-pointer", () => ({
  usePrefersCoarsePointer: () => prefersCoarse.value,
}));

beforeEach(() => {
  stubApi(
    {
      "GET /api/settings/playback": playbackSettings(),
      // Held open: tests that do not seed the details see them loading.
      "GET /api/movies/22/technical-details": () => new Promise(() => {}),
    },
    { user: null },
  );
});

afterEach(() => {
  prefersCoarse.value = false;
});

// The default English SDH subtitle this dialog's fixtures carry.
function sdhSubtitle(overrides: Partial<SubtitleType> = {}): SubtitleType {
  return subtitleStream({
    stream_index: 3,
    title: nullableString("SDH"),
    is_default: true,
    ...overrides,
  });
}

function technicalDetails(): ApiResponseType<MovieTechnicalDetailsResponse> {
  return apiSuccess(movieTechnicalDetails({
    video_streams: [videoStream()],
    audio_streams: [
      audioStream({ title: nullableString("English Stereo") }),
      audioStream({
        id: 2,
        stream_index: 2,
        language: nullableString("spa"),
        title: nullableString("Spanish Stereo"),
      }),
    ],
    subtitles: [sdhSubtitle()],
  }));
}

describe("PlaybackSettingsDialog", () => {
  // A room's track can come from another app. The dialog here offers no way to pick it.
  it("keeps subtitles that it could not choose when only the quality changes", async () => {
    prefersCoarse.value = true;
    const user = userEvent.setup();
    const onSave = vi.fn();
    const queryClient = createTestQueryClient();
    const details = technicalDetails();
    if (!details.error) details.data.subtitles = [sdhSubtitle({ codec: "hdmv_pgs_subtitle" })];
    queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 22], details);
    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "remux", audioTrack: 0, subtitleTrack: 0 }}
        keepsSettings
        onSave={onSave}
      />,
      { queryClient },
    );

    await user.selectOptions(screen.getByLabelText("Playback"), "720p_3mbps");
    await user.click(screen.getByRole("button", { name: "Done" }));

    expect(onSave).toHaveBeenCalledExactlyOnceWith({
      mode: "720p_3mbps",
      audioTrack: 0,
      subtitleTrack: 0,
    });
  });

  // Another tab of the owner's changes the room from Direct, which this browser cannot
  // play and offers only while the room has it, to Original video.
  it.each([
    ["nothing", [], "remux"],
    ["another quality", ["720p_3mbps"], "720p_3mbps"],
    ["the quality that goes", ["remux", "direct"], "remux"],
  ])("saves what it shows when the settings change after %s was chosen", async (_, choices, saved) => {
    prefersCoarse.value = true;
    const user = userEvent.setup();
    const onSave = vi.fn();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 22], technicalDetails());
    const dialog = (mode: "direct" | "remux", audioTrack: number) => (
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode, audioTrack, subtitleTrack: null }}
        capabilities={{ canPlay: () => "", hevcCopy: browserCapabilities.hevcCopy }}
        keepsSettings
        onSave={onSave}
      />
    );
    const { rerender } = renderWithQueryClient(dialog("direct", 0), { queryClient });
    const quality = screen.getByLabelText("Playback");
    expect(quality).toHaveValue("direct");
    for (const choice of choices) await user.selectOptions(quality, choice);

    rerender(dialog("remux", 1));
    expect(quality).toHaveValue(saved);
    await user.selectOptions(screen.getByLabelText("Subtitles"), "0");
    await user.click(screen.getByRole("button", { name: "Done" }));

    expect(onSave).toHaveBeenCalledExactlyOnceWith({
      mode: saved,
      audioTrack: choices.length === 1 ? 0 : 1,
      subtitleTrack: 0,
    });
  });

  it("renders labelled controls inside the media dialog surface", () => {
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 22], technicalDetails());

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={vi.fn()}
      />,
      { queryClient },
    );

    // A dialog over media: the card surface with the floating elevation,
    // and no entrance animation under reduced motion.
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveClass(
      "bg-card",
      "shadow-floating",
      "motion-reduce:animate-none",
    );
    expect(dialog).not.toHaveClass("shadow-lg");
    expect(
      screen.getByRole("heading", { name: "Playback Settings" }),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Playback")).toBeInTheDocument();
    expect(screen.getByLabelText("Audio Track")).toBeInTheDocument();
    expect(screen.getByLabelText("Subtitles")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Done" })).toBeInTheDocument();
  });

  it("saves the selected mode, audio track, and subtitle as one draft", () => {
    prefersCoarse.value = true;
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(
      [MOVIE_TECHNICAL_DETAILS_KEY, 22],
      technicalDetails(),
    );
    const onSave = vi.fn();

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={onSave}
      />,
      { queryClient },
    );

    fireEvent.change(screen.getByLabelText("Playback"), {
      target: { value: "720p_3mbps" },
    });
    fireEvent.change(screen.getByLabelText("Audio Track"), {
      target: { value: "1" },
    });
    fireEvent.change(screen.getByLabelText("Subtitles"), {
      target: { value: "0" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Done" }));

    expect(onSave).toHaveBeenCalledWith({
      mode: "720p_3mbps",
      audioTrack: 1,
      subtitleTrack: 0,
    });
  });

  it.each([
    "hdmv_pgs_subtitle",
    " HDMV_PGS_SUBTITLE ",
  ])("disables image-based %j subtitle options", (codec) => {
    prefersCoarse.value = true;
    const queryClient = createTestQueryClient();
    const details = technicalDetails();
    details.data!.subtitles.push({
      ...sdhSubtitle(),
      id: 2,
      stream_index: 4,
      codec,
      title: nullableString("Signs"),
    });
    queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 22], details);

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={vi.fn()}
      />,
      { queryClient },
    );

    const bitmapOption = screen.getByRole("option", {
      name: /\(image-based\)/,
    });
    expect(bitmapOption).toBeDisabled();

    const textOption = screen.getByRole("option", { name: /SDH/ });
    expect(textOption).not.toBeDisabled();
  });

  it.each([
    "hdmv_text_subtitle",
    " DVB_Teletext ",
  ])("disables %j subtitle options the server cannot decode", (codec) => {
    prefersCoarse.value = true;
    const queryClient = createTestQueryClient();
    const details = technicalDetails();
    details.data!.subtitles.push({
      ...sdhSubtitle(),
      id: 2,
      stream_index: 4,
      codec,
      title: nullableString("Text"),
    });
    queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 22], details);

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={vi.fn()}
      />,
      { queryClient },
    );

    const undecodableOption = screen.getByRole("option", { name: /Text.*\(not supported\)$/ });
    expect(undecodableOption).toBeDisabled();
    expect(screen.queryByRole("option", { name: /image-based/ })).not.toBeInTheDocument();

    const textOption = screen.getByRole("option", { name: /SDH/ });
    expect(textOption).not.toBeDisabled();
  });

  it("offers no modes and disables saving while technical details load", () => {
    prefersCoarse.value = true;
    const queryClient = createTestQueryClient();

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={vi.fn()}
      />,
      { queryClient },
    );

    const modeSelect = screen.getByLabelText("Playback");
    expect(modeSelect).toBeDisabled();
    expect(
      screen.queryByRole("option", { name: /Original file/ }),
    ).toBeNull();

    expect(screen.getByRole("button", { name: "Done" })).toBeDisabled();
    expect(
      screen.getAllByText(PLAYBACK_SETTINGS_SUMMARY_LOADING).length,
    ).toBeGreaterThan(0);
  });

  it("reports a failed technical-details load instead of offering no modes", () => {
    prefersCoarse.value = true;
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(
      [MOVIE_TECHNICAL_DETAILS_KEY, 22],
      apiFailure("failed to read streams", 500),
    );

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={vi.fn()}
      />,
      { queryClient },
    );

    expect(screen.getByRole("alert")).toHaveTextContent(
      "The movie's technical details could not be loaded.",
    );
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
    expect(
      screen.queryByText("No playback modes are available for this movie yet."),
    ).toBeNull();
    expect(screen.getByLabelText("Playback")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Done" })).toBeDisabled();
  });

  it("only offers modes the source supports once technical details arrive", () => {
    prefersCoarse.value = true;
    const queryClient = createTestQueryClient();
    const details = technicalDetails();
    details.data!.movie.mime_type = "video/x-matroska";
    details.data!.movie.container = "mkv";
    details.data!.video_streams[0].codec = "hevc";
    queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 22], details);

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={vi.fn()}
      />,
      { queryClient },
    );

    expect(
      screen.queryByRole("option", { name: /Original file/ }),
    ).toBeNull();
    expect(
      screen.queryByRole("option", { name: /Original video/ }),
    ).toBeNull();
    expect(
      screen.getByRole("option", { name: /1080p — best quality/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("option", { name: /720p — lower bandwidth/ }),
    ).toBeInTheDocument();
  });

  it.each([
    ["native", true],
    ["Radix", false],
  ])(
    "keeps %s playback and audio controls disabled when the source has no mode",
    (_, coarsePointer) => {
      prefersCoarse.value = coarsePointer;
      const queryClient = createTestQueryClient();
      const details = technicalDetails();
      details.data!.movie.mime_type = "video/x-matroska";
      details.data!.movie.container = "mkv";
      details.data!.video_streams = [];
      queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 22], details);
      const onSave = vi.fn();

      renderWithQueryClient(
        <PlaybackSettingsDialog
          movieId={22}
          open
          onOpenChange={vi.fn()}
          settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
          onSave={onSave}
        />,
        { queryClient },
      );

      const modeSelect = screen.getByLabelText("Playback");
      const audioSelect = screen.getByLabelText("Audio Track");
      const doneButton = screen.getByRole("button", { name: "Done" });

      expect(modeSelect).toBeDisabled();
      expect(audioSelect).toBeDisabled();
      expect(doneButton).toBeDisabled();

      if (coarsePointer) {
        fireEvent.change(audioSelect, { target: { value: "1" } });
      } else {
        fireEvent.click(audioSelect);
      }
      fireEvent.click(doneButton);

      expect(modeSelect).toBeDisabled();
      expect(audioSelect).toBeDisabled();
      expect(doneButton).toBeDisabled();
      expect(onSave).not.toHaveBeenCalled();
    },
  );

  // The list is positioned `fixed`. Inside the dialog, whose centring
  // transform moves fixed children, it opened half a screen from its field.
  it("opens a select's list outside the dialog on a fine pointer", () => {
    prefersCoarse.value = false;
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([MOVIE_TECHNICAL_DETAILS_KEY, 22], technicalDetails());

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={vi.fn()}
      />,
      { queryClient },
    );

    // Looked up before the list opens: an open list hides the dialog from
    // the accessibility tree.
    const dialog = screen.getByRole("dialog", { name: "Playback Settings" });
    fireEvent.keyDown(screen.getByLabelText("Subtitles"), { key: "Enter" });

    const list = screen.getByRole("listbox");
    expect(dialog).not.toContainElement(list);
    expect(list.closest("[data-slot='select-content']")).not.toBeNull();
  });

  it("switches direct play to remux when a non-first audio track is picked", () => {
    prefersCoarse.value = true;
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(
      [MOVIE_TECHNICAL_DETAILS_KEY, 22],
      technicalDetails(),
    );
    const onSave = vi.fn();

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "direct", audioTrack: 0, subtitleTrack: null }}
        onSave={onSave}
      />,
      { queryClient },
    );

    const modeSelect = screen.getByLabelText("Playback");
    const audioSelect = screen.getByLabelText("Audio Track");
    expect(modeSelect).toHaveValue("direct");
    expect(screen.queryByText(AUDIO_TRACK_MODE_NOTE)).toBeNull();
    expect(audioSelect).not.toHaveAttribute("aria-describedby");

    fireEvent.change(audioSelect, { target: { value: "1" } });

    expect(modeSelect).toHaveValue("remux");
    expect(screen.getByText(AUDIO_TRACK_MODE_NOTE)).toBeInTheDocument();
    expect(audioSelect).toHaveAttribute(
      "aria-describedby",
      AUDIO_TRACK_MODE_NOTE_ID,
    );
    expect(modeSelect).toHaveAttribute(
      "aria-describedby",
      AUDIO_TRACK_MODE_NOTE_ID,
    );

    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(onSave).toHaveBeenCalledWith({
      mode: "remux",
      audioTrack: 1,
      subtitleTrack: null,
    });
  });

  it("snaps the audio track back to the first stream when direct play is chosen", () => {
    prefersCoarse.value = true;
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(
      [MOVIE_TECHNICAL_DETAILS_KEY, 22],
      technicalDetails(),
    );
    const onSave = vi.fn();

    renderWithQueryClient(
      <PlaybackSettingsDialog
        movieId={22}
        open
        onOpenChange={vi.fn()}
        settings={{ mode: "remux", audioTrack: 1, subtitleTrack: null }}
        onSave={onSave}
      />,
      { queryClient },
    );

    const modeSelect = screen.getByLabelText("Playback");
    const audioSelect = screen.getByLabelText("Audio Track");
    expect(screen.getByText(AUDIO_TRACK_MODE_NOTE)).toBeInTheDocument();

    fireEvent.change(modeSelect, { target: { value: "direct" } });

    expect(audioSelect).toHaveValue("0");
    expect(screen.queryByText(AUDIO_TRACK_MODE_NOTE)).toBeNull();
    expect(modeSelect).not.toHaveAttribute("aria-describedby");

    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(onSave).toHaveBeenCalledWith({
      mode: "direct",
      audioTrack: 0,
      subtitleTrack: null,
    });
  });
});
