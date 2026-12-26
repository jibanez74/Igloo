import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import CreateWatchRoomDialog from "@/components/watch-room/CreateWatchRoomDialog";
import {
  MOVIE_TECHNICAL_DETAILS_KEY,
  PLAYBACK_SETTINGS_SUMMARY_LOADING,
  WATCH_ROOM_INVITE_USERS_KEY,
  WATCH_ROOMS_KEY,
} from "@/lib/constants";
import type { ApiResponseType } from "@/types/api";
import type {
  CreateWatchRoomResponseType,
  WatchRoomInviteUsersResponseType,
} from "@/types/watch-rooms";
import type {
  MovieTechnicalDetailsResponse,
  SubtitleType,
} from "@/types/movies";
import type { BrowserCapabilities } from "@/lib/browser-capabilities";
import { nullableInt64, nullableString } from "../helpers/fixtures";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import {
  audioStream,
  movieTechnicalDetails,
  subtitleStream,
  videoStream,
} from "../helpers/tech-details";
import { apiFailure, apiSuccess } from "../helpers/api";
import { goOffline } from "../helpers/offline";
import { expectDialogHeld } from "../helpers/held-dialog";

// A browser that takes any HEVC copy, so a room's own refusal is what keeps
// remux off an HEVC source.
vi.mock("@/lib/browser-capabilities", () => ({
  browserCapabilities: {
    nativeHls: false,
    hevcCopy: { decodesHevc: true, hdrDisplay: true },
    canPlay: () => "probably",
  } satisfies BrowserCapabilities,
}));

const createWatchRoomMock = vi.fn();
// Lets a test end the session at a chosen moment: the dialog's own check after
// its refetch, and useSessionMutation's at each callback, read it.
const sessionEnded = vi.hoisted(() => ({ value: false }));

vi.mock("@/lib/session", async importOriginal => {
  const actual = await importOriginal<typeof import("@/lib/session")>();
  return {
    ...actual,
    sessionEndedSince: (stamp: { session: number } | undefined) =>
      sessionEnded.value || actual.sessionEndedSince(stamp),
  };
});
const getMovieTechnicalDetailsMock = vi.fn();
const navigateMock = vi.fn();
const location = { pathname: "/movies/22" };
const showActionFailedMock = vi.fn();
const showCreatedMock = vi.fn();
const showValidationErrorMock = vi.fn();

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWith({
    useNavigate: () => navigateMock,
    useRouter: () => ({ state: { location } }),
  }),
);

vi.mock("@/lib/api", async importOriginal => {
  const { apiSuccess, mockApiRequest } = await import("../helpers/api");
  const { playbackSettings } = await import("../helpers/fixtures");
  return {
    ...(await mockApiRequest(importOriginal, {
      "/api/movies/22/technical-details": () => getMovieTechnicalDetailsMock(),
      "/api/settings/playback": () => apiSuccess(playbackSettings()),
    })),
    createWatchRoom: (...args: unknown[]) => createWatchRoomMock(...args),
  };
});

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  showActionFailed: (...args: unknown[]) => showActionFailedMock(...args),
  showCreated: (...args: unknown[]) => showCreatedMock(...args),
  showValidationError: (...args: unknown[]) => showValidationErrorMock(...args),
}));

// The default English SDH subtitle this dialog's fixtures carry.
function sdhSubtitle(overrides: Partial<SubtitleType> = {}): SubtitleType {
  return subtitleStream({
    stream_index: 3,
    title: nullableString("SDH"),
    is_default: true,
    ...overrides,
  });
}

function technicalDetails(
  video = videoStream(),
): ApiResponseType<MovieTechnicalDetailsResponse> {
  return apiSuccess(
    movieTechnicalDetails({
      video_streams: [video],
      audio_streams: [
        audioStream(),
        audioStream({
          id: 2,
          stream_index: 2,
          language: { String: "spa", Valid: true },
        }),
      ],
      subtitles: [sdhSubtitle()],
    }),
  );
}

function inviteUsers(): ApiResponseType<WatchRoomInviteUsersResponseType> {
  return apiSuccess({
    users: [
      {
        id: 2,
        name: "Dana Scully",
        email: "dana@example.com",
        avatar: null,
      },
      {
        id: 3,
        name: "Fox Mulder",
        email: "fox@example.com",
        avatar: "/api/static/avatars/fox.webp",
      },
    ],
  });
}

type DialogProps = ComponentProps<typeof CreateWatchRoomDialog>;

function renderDialog(
  overrides: Partial<DialogProps> = {},
  { seedTechnicalDetails = true, video = videoStream() } = {},
) {
  const queryClient = createTestQueryClient();
  queryClient.setQueryData([WATCH_ROOM_INVITE_USERS_KEY], inviteUsers());
  if (seedTechnicalDetails) {
    queryClient.setQueryData(
      [MOVIE_TECHNICAL_DETAILS_KEY, 22],
      technicalDetails(video),
    );
  }

  const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");
  const onOpenChange = vi.fn();
  const props: DialogProps = {
    movieId: 22,
    movieTitle: "Arrival",
    playbackSettings: {
      mode: "direct",
      audioTrack: 1,
      subtitleTrack: 0,
    },
    open: true,
    onOpenChange,
    ...overrides,
  };

  return {
    invalidateSpy,
    onOpenChange,
    ...renderWithQueryClient(<CreateWatchRoomDialog {...props} />, {
      queryClient,
    }),
  };
}

beforeEach(() => {
  location.pathname = "/movies/22";
  createWatchRoomMock.mockReset();
  getMovieTechnicalDetailsMock.mockReset();
  getMovieTechnicalDetailsMock.mockReturnValue(new Promise(() => {}));
});

describe("CreateWatchRoomDialog", () => {
  it("filters invitees by name or email without losing the selected users", async () => {
    const user = userEvent.setup();
    renderDialog();

    expect(screen.getByText("Dana Scully")).toBeInTheDocument();
    expect(screen.getByText("Fox Mulder")).toBeInTheDocument();

    await user.type(screen.getByLabelText("Search users"), "fox@example");

    expect(screen.queryByText("Dana Scully")).not.toBeInTheDocument();
    expect(screen.getByText("Fox Mulder")).toBeInTheDocument();

    await user.click(screen.getByRole("checkbox", { name: /invite fox mulder/i }));
    expect(screen.getByText("1 selected")).toBeInTheDocument();

    await user.clear(screen.getByLabelText("Search users"));

    const chip = screen.getByRole("button", {
      name: /remove fox mulder from invited users/i,
    });
    // An actionable chip is a Button (design-system §1.6), so it is ringed.
    expect(chip).toHaveAttribute("data-variant", "outline");
    expect(chip).toHaveAttribute("data-shape", "pill");
    expect(screen.getByText("Dana Scully")).toBeInTheDocument();
  });

  // A chip sits inside the form before its submit button; as a default
  // submit button, Enter in the search field would remove that invitee.
  it("keeps the invitees when Enter is pressed in the search field", async () => {
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByRole("checkbox", { name: /invite fox mulder/i }));
    await user.type(screen.getByLabelText("Search users"), "dana{Enter}");

    expect(
      screen.getByRole("button", { name: /remove fox mulder from invited users/i }),
    ).toHaveAttribute("type", "button");
    expect(screen.getByText("1 selected")).toBeInTheDocument();
  });

  it("requires at least one invited user before creating a room", async () => {
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByRole("button", { name: "Create and join room" }));

    expect(showValidationErrorMock).toHaveBeenCalledWith(
      "Select at least one person to invite.",
    );
    expect(createWatchRoomMock).not.toHaveBeenCalled();
  });

  // Before technical details resolve, getAvailableModes optimistically keeps
  // `direct`, so an early submit would post a mode the source may not support
  // and the server would reject the room. The presets section has to say why
  // the button is disabled, or it reads as broken.
  it("cannot create a room until technical details resolve", async () => {
    const user = userEvent.setup();
    renderDialog({}, { seedTechnicalDetails: false });

    await user.click(
      screen.getByRole("checkbox", { name: /invite dana scully/i }),
    );

    expect(
      screen.getByRole("button", { name: "Create and join room" }),
    ).toBeDisabled();
    expect(
      screen.getByText(PLAYBACK_SETTINGS_SUMMARY_LOADING, { selector: "[role=status]" }),
    ).toBeInTheDocument();
    expect(createWatchRoomMock).not.toHaveBeenCalled();
  });

  it("reports a technical-details failure instead of leaving the button silently disabled", async () => {
    getMovieTechnicalDetailsMock.mockResolvedValue(
      apiFailure("Technical details are unavailable."),
    );
    renderDialog({}, { seedTechnicalDetails: false });

    expect(
      await screen.findByText("Technical details are unavailable."),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Create and join room" }),
    ).toBeDisabled();
    expect(screen.queryByText(PLAYBACK_SETTINGS_SUMMARY_LOADING)).not.toBeInTheDocument();
  });

  it("names the direct-play audio language, as the player's badge does", () => {
    renderDialog({
      playbackSettings: { mode: "direct", audioTrack: 0, subtitleTrack: null },
    });

    const playback = screen.getByText("Playback").nextElementSibling;
    expect(playback).toHaveTextContent("Original file — English audio");
  });

  it("creates the room with resolved playback settings and navigates to it", async () => {
    createWatchRoomMock.mockResolvedValue(
      apiSuccess<CreateWatchRoomResponseType>({ room_id: 123 }),
    );

    const user = userEvent.setup();
    const { invalidateSpy, onOpenChange } = renderDialog();

    await user.click(screen.getByRole("checkbox", { name: /invite dana scully/i }));
    await user.click(screen.getByRole("button", { name: "Create and join room" }));

    await waitFor(() => {
      // The room is asked for the second audio track, which direct playback
      // cannot deliver, so the resolved settings send remux instead.
      expect(createWatchRoomMock).toHaveBeenCalledWith({
        movie_id: 22,
        mode: "remux",
        audio_track: 1,
        subtitle_track: 0,
        invited_user_ids: [2],
      });
    });

    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: [WATCH_ROOMS_KEY],
    });
    expect(showCreatedMock).toHaveBeenCalledWith(
      "Watch room",
      "\"Arrival\" is ready to watch together.",
    );
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(navigateMock).toHaveBeenCalledWith({
      to: "/watch-rooms/$id",
      params: { id: 123 },
    });
  });

  it("neither toasts nor navigates when the session ends during the rooms refetch", async () => {
    createWatchRoomMock.mockResolvedValue(
      apiSuccess<CreateWatchRoomResponseType>({ room_id: 123 }),
    );
    const user = userEvent.setup();
    const { invalidateSpy } = renderDialog();
    let finishRefetch: () => void = () => {};
    const refetch = new Promise<void>((resolve) => {
      finishRefetch = resolve;
    });
    invalidateSpy.mockImplementation(() => refetch);

    await user.click(screen.getByRole("checkbox", { name: /invite dana scully/i }));
    await user.click(screen.getByRole("button", { name: "Create and join room" }));
    await waitFor(() => expect(invalidateSpy).toHaveBeenCalled());

    sessionEnded.value = true;
    try {
      await act(async () => {
        finishRefetch();
        await refetch;
      });

      expect(showCreatedMock).not.toHaveBeenCalled();
      expect(navigateMock).not.toHaveBeenCalled();
    } finally {
      sessionEnded.value = false;
    }
  });

  // The server never copies HEVC into a room, so a room asked for remux of
  // an HEVC file would get a transcode it never agreed to.
  it("never creates a remux room for an HEVC source", async () => {
    createWatchRoomMock.mockResolvedValue(
      apiSuccess<CreateWatchRoomResponseType>({ room_id: 124 }),
    );

    const user = userEvent.setup();
    renderDialog(
      { playbackSettings: { mode: "remux", audioTrack: 0, subtitleTrack: null } },
      {
        video: videoStream({
          codec: "hevc",
          codec_profile: nullableString("Main 10"),
          bit_depth: nullableInt64(10),
          pixel_format: nullableString("yuv420p10le"),
        }),
      },
    );

    await user.click(screen.getByRole("checkbox", { name: /invite dana scully/i }));
    await user.click(screen.getByRole("button", { name: "Create and join room" }));

    await waitFor(() => expect(createWatchRoomMock).toHaveBeenCalled());
    expect(createWatchRoomMock.mock.calls[0][0]).toMatchObject({
      mode: "1080p_8mbps",
    });
  });

  it("keeps the dialog open and reports API errors", async () => {
    createWatchRoomMock.mockResolvedValue(apiFailure("No HLS profile is available."));

    const user = userEvent.setup();
    const { onOpenChange } = renderDialog();

    await user.click(screen.getByRole("checkbox", { name: /invite dana scully/i }));
    await user.click(screen.getByRole("button", { name: "Create and join room" }));

    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "create watch room",
        expect.objectContaining(apiFailure("No HLS profile is available.")),
      );
    });

    expect(onOpenChange).not.toHaveBeenCalledWith(false);
    expect(navigateMock).not.toHaveBeenCalled();
    expect(screen.getByText("Watch together")).toBeInTheDocument();
  });

  // The room is made either way, and its answer opens it.
  it("stays open while the room is being created", async () => {
    const user = userEvent.setup();
    createWatchRoomMock.mockReturnValue(new Promise(() => {}));
    const { onOpenChange } = renderDialog();

    const dana = await screen.findByRole("checkbox", { name: /Dana Scully/ });
    await user.click(dana);
    await user.click(screen.getByRole("button", { name: "Create and join room" }));

    await expectDialogHeld(user, screen.getByRole("dialog"), "Creating room…");
    // Who is invited does not change under the request.
    await user.click(dana);
    await user.click(screen.getByRole("button", { name: "Remove Dana Scully from invited users" }));
    expect(dana).toBeChecked();
    expect(createWatchRoomMock).toHaveBeenCalledOnce();
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it("does not open the room for a reader who left the page", async () => {
    const user = userEvent.setup();
    let answer: (value: unknown) => void = () => {};
    createWatchRoomMock.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    const { unmount } = renderDialog();

    await user.click(await screen.findByRole("checkbox", { name: /Dana Scully/ }));
    await user.click(screen.getByRole("button", { name: "Create and join room" }));
    await waitFor(() => expect(createWatchRoomMock).toHaveBeenCalledOnce());
    unmount();
    await act(async () => answer(apiSuccess<CreateWatchRoomResponseType>({ room_id: 123 })));

    await waitFor(() => expect(showCreatedMock).toHaveBeenCalledOnce());
    // One task covers whatever follows the toast.
    await act(() => new Promise(resolve => setTimeout(resolve, 0)));
    expect(navigateMock).not.toHaveBeenCalled();
  });

  it("does not open the room for a reader whose next page is still loading", async () => {
    const user = userEvent.setup();
    let answer: (value: unknown) => void = () => {};
    createWatchRoomMock.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    const { onOpenChange } = renderDialog();

    await user.click(await screen.findByRole("checkbox", { name: /Dana Scully/ }));
    await user.click(screen.getByRole("button", { name: "Create and join room" }));
    await waitFor(() => expect(createWatchRoomMock).toHaveBeenCalledOnce());
    location.pathname = "/movies";
    await act(async () => answer(apiSuccess<CreateWatchRoomResponseType>({ room_id: 123 })));

    await waitFor(() => expect(onOpenChange).toHaveBeenCalledExactlyOnceWith(false));
    expect(navigateMock).not.toHaveBeenCalled();
  });

  it("does not wait for the connection with the dialog held open", async () => {
    const user = userEvent.setup();
    createWatchRoomMock.mockResolvedValue(apiFailure("offline"));
    const { onOpenChange } = renderDialog();

    await user.click(await screen.findByRole("checkbox", { name: /Dana Scully/ }));
    goOffline();
    await user.click(screen.getByRole("button", { name: "Create and join room" }));

    await waitFor(() => expect(showActionFailedMock).toHaveBeenCalledOnce());
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });
});
