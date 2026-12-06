import type { ReactNode } from "react";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AudioPlayerNowPlayingContext } from "@/context/audio-player-contexts";
import {
  GENERAL_SETTINGS_KEY,
  MOTION_CONTROL_THUMB_TRANSFORM_CLASS,
  MOTION_SETTINGS_SURFACE_CLASS,
  PLAYBACK_SETTINGS_KEY,
  SETTINGS_KEY,
} from "@/lib/constants";
import type { AudioPlayerNowPlaying } from "@/types/audio-player";
import { runContentFadeTransitionTimeout } from "../helpers/content-fade-transition";
import { stubApi } from "../helpers/api";
import { restoreMatchMedia, expectNoClass } from "../helpers/dom";
import { playbackSettings } from "../helpers/fixtures";
import { renderRoute } from "../helpers/render-route";
import { scanStatuses } from "../helpers/scan-status";

// The shell mounts the real player, whose state would shadow the wrapper's
// now-playing slice below; these tests only need the shell to see one.
vi.mock("@/context/AudioPlayerContext", () => ({
  AudioPlayerProvider: ({ children }: { children: ReactNode }) => children,
}));

const originalStartViewTransition = (document as Document & {
  startViewTransition?: unknown;
}).startViewTransition;

function generalSettings() {
  return {
    tmdb_key: null,
    spotify_client_id: null,
    spotify_client_secret: null,
    enable_apple_lookups: true,
    enable_musicbrainz: true,
    musicbrainz_url: "https://musicbrainz.org",
    theaudiodb_key: null,
    fanarttv_key: null,
    enable_watcher: false,
    download_images: true,
    static_dir: "/var/lib/igloo/static",
    transcode_dir: "/var/lib/igloo/transcode",
  };
}

function librarySettings() {
  return {
    movies_dir: "/media/movies",
    shows_dir: "/media/shows",
    music_dir: "/media/music",
  };
}

function mockSettingsFetch() {
  stubApi(
    {
      "/api/settings/general": { settings: generalSettings() },
      // The shell's own requests.
      "/api/notifications/unread-count": { unread_count: 0 },
      "/api/settings/scan": scanStatuses(),
      "/api/settings/playback": {
        settings: playbackSettings({ server_upload_mbps: 20 }),
      },
      "/api/settings": librarySettings(),
      // What the libraries, playback and account tabs load beside the form.
      "/api/movies/stats": { total_movies: 0 },
      "/api/shows/stats": { total_shows: 0, total_seasons: 0, total_episodes: 0 },
      "/api/music/stats": { total_albums: 0, total_tracks: 0, total_musicians: 0 },
      "/api/user/preferences/trailers": { enabled: false, count: 2, source: "both" },
      "/api/tmdb/status": { available: true },
      "/api/devices": { devices: [] },
    },
    {
      user: {
        name: "Settings User",
        email: "settings@example.com",
        is_admin: true,
      },
    },
  );
}

async function renderSettingsRoute(
  initialEntry: string,
  nowPlaying: AudioPlayerNowPlaying | null = null,
) {
  mockSettingsFetch();

  const { queryClient, router } = await renderRoute(initialEntry, {
    wrapper: children => (
      <AudioPlayerNowPlayingContext.Provider value={nowPlaying}>
        {children}
      </AudioPlayerNowPlayingContext.Provider>
    ),
  });

  return { queryClient, router };
}

afterEach(() => {
  vi.clearAllTimers();
  vi.useRealTimers();
  restoreMatchMedia();

  if (originalStartViewTransition === undefined) {
    Reflect.deleteProperty(document, "startViewTransition");
  } else {
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: originalStartViewTransition,
    });
  }
});

describe("settings page header", () => {
  it("is the shared page header, describing what an admin can change", async () => {
    await renderSettingsRoute("/settings");

    const title = await screen.findByRole("heading", {
      level: 1,
      name: "Settings",
    });
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(
      screen.getByText("Manage the server, your account and users."),
    ).toBeInTheDocument();
    // The libraries' header: it enters with the page.
    expect(title.closest("header")?.className).toContain("animate-in");
  });
});

describe("settings route tab transitions", () => {
  it("delays tab route changes without using native view transitions", async () => {
    const user = userEvent.setup();
    const setTimeoutSpy = vi.spyOn(window, "setTimeout");
    const startViewTransition = vi.fn((callback: () => void) => {
      callback();
      return {
        finished: Promise.resolve(),
        ready: Promise.resolve(),
        updateCallbackDone: Promise.resolve(),
        skipTransition: vi.fn(),
      };
    });

    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: startViewTransition,
    });

    await renderSettingsRoute("/settings");

    expect(await screen.findByText("Application behavior")).toBeInTheDocument();

    // Warm the route module so navigation renders without a cold dynamic
    // import racing the waitFor timeout on slow CI runners.
    await import("@/routes/_auth/settings/account");

    await user.click(screen.getByRole("tab", { name: "Account" }));

    expect(screen.getByText("Application behavior")).toBeInTheDocument();
    expect(screen.queryByText("Profile information")).not.toBeInTheDocument();
    expect(startViewTransition).not.toHaveBeenCalled();

    await runContentFadeTransitionTimeout(setTimeoutSpy);

    await waitFor(() => {
      expect(screen.getByText("Profile information")).toBeInTheDocument();
    });
    expect(startViewTransition).not.toHaveBeenCalled();
  });

  it("uses shared motion contracts for settings surfaces and switches", async () => {
    await renderSettingsRoute("/settings");

    const title = await screen.findByText("Application behavior");
    expect(title.closest('[data-slot="card"]')).toHaveClass(
      ...MOTION_SETTINGS_SURFACE_CLASS.split(" "),
    );

    const savePanel =
      screen.getByText("General settings").parentElement?.parentElement;
    expect(savePanel).toHaveClass(...MOTION_SETTINGS_SURFACE_CLASS.split(" "));
    // Opaque and in flow while clean; the floating, translucent bar used to
    // let the form read through it (design-system §3.7).
    expect(savePanel).toHaveClass("bg-card");
    expectNoClass(savePanel, "sticky", "backdrop-blur-md");
    expect(savePanel).toHaveTextContent("No unsaved changes");
    expect(screen.getByRole("button", { name: "Reset" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save settings" })).toBeDisabled();

    const user = userEvent.setup();
    await user.type(screen.getByLabelText("Static directory"), "x");
    expect(savePanel).toHaveClass("sticky", "bottom-4");
    expect(savePanel).toHaveTextContent(
      "Saved settings are used by the backend on future requests.",
    );
    expect(screen.getByRole("button", { name: "Reset" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Save settings" })).toBeEnabled();

    const switchControl = screen.getByRole("switch", { name: "Library watcher" });
    expect(switchControl).toHaveClass(
      ...MOTION_SETTINGS_SURFACE_CLASS.split(" "),
    );
    expect(switchControl.firstElementChild).toHaveClass(
      ...MOTION_CONTROL_THUMB_TRANSFORM_CLASS.split(" "),
    );
  });

  it("keeps sticky actions above the minimized audio player", async () => {
    await renderSettingsRoute("/settings", {
      currentTrackId: 1,
      isPlaying: true,
      isExpanded: false,
    });

    const savePanel =
      (await screen.findByText("General settings")).parentElement?.parentElement;
    // The offset only matters once the bar sticks, which it does while dirty.
    const user = userEvent.setup();
    await user.type(screen.getByLabelText("Static directory"), "x");
    expect(savePanel).toHaveClass("sticky", "bottom-28", "sm:bottom-24");
    expect(savePanel).not.toHaveClass("bottom-4");
  });
});

describe("settings form query updates", () => {
  it("updates a clean general settings form when query data changes", async () => {
    const { queryClient } = await renderSettingsRoute("/settings");

    expect(await screen.findByLabelText("Static directory")).toHaveValue(
      "/var/lib/igloo/static",
    );

    await act(async () => {
      queryClient.setQueryData([GENERAL_SETTINGS_KEY], {
        error: false,
        data: {
          settings: {
            ...generalSettings(),
            static_dir: "/srv/igloo/static",
            transcode_dir: "/srv/igloo/transcode",
          },
        },
      });
    });

    await waitFor(() => {
      expect(screen.getByLabelText("Static directory")).toHaveValue(
        "/srv/igloo/static",
      );
    });
  });

  it("preserves dirty general settings edits until reset", async () => {
    const user = userEvent.setup();
    const { queryClient } = await renderSettingsRoute("/settings");

    const staticDirectory = await screen.findByLabelText("Static directory");
    await user.clear(staticDirectory);
    await user.type(staticDirectory, "/draft/static");

    await act(async () => {
      queryClient.setQueryData([GENERAL_SETTINGS_KEY], {
        error: false,
        data: {
          settings: {
            ...generalSettings(),
            static_dir: "/srv/igloo/static",
            transcode_dir: "/srv/igloo/transcode",
          },
        },
      });
    });

    expect(screen.getByLabelText("Static directory")).toHaveValue(
      "/draft/static",
    );

    await user.click(screen.getByRole("button", { name: "Reset" }));

    expect(screen.getByLabelText("Static directory")).toHaveValue(
      "/srv/igloo/static",
    );
    expect(screen.getByRole("button", { name: "Reset" })).toBeDisabled();
    expect(screen.getByText("No unsaved changes")).toBeInTheDocument();
  });

  it("drops a field's validation error once that field is edited, even back to its saved value", async () => {
    const user = userEvent.setup();
    await renderSettingsRoute("/settings");

    const staticDirectory = await screen.findByLabelText("Static directory");
    const transcodeDirectory = screen.getByLabelText("Transcode directory");
    const message = "Static directory is required.";

    await user.clear(staticDirectory);
    await user.click(screen.getByRole("button", { name: "Save settings" }));
    expect(staticDirectory).toHaveAttribute("aria-invalid", "true");
    expect(screen.getAllByText(message).length).toBeGreaterThan(0);

    // An edit elsewhere leaves the flagged field's error alone.
    await user.type(transcodeDirectory, "x");
    expect(staticDirectory).toHaveAttribute("aria-invalid", "true");
    await user.type(transcodeDirectory, "{Backspace}");

    // Restoring the saved value leaves nothing to save or reset, so the
    // error has to go with the edit.
    await user.type(staticDirectory, "/var/lib/igloo/static");
    expect(staticDirectory).not.toHaveAttribute("aria-invalid", "true");
    expect(screen.queryByText(message)).toBeNull();
    expect(screen.getByText("No unsaved changes")).toBeInTheDocument();
  });

  it("updates a clean libraries settings form when query data changes", async () => {
    const { queryClient } = await renderSettingsRoute("/settings/libraries");

    expect(await screen.findByLabelText("Movies library path")).toHaveValue(
      "/media/movies",
    );

    await act(async () => {
      queryClient.setQueryData([SETTINGS_KEY], {
        error: false,
        data: {
          ...librarySettings(),
          movies_dir: "/srv/movies",
          music_dir: "/srv/music",
        },
      });
    });

    await waitFor(() => {
      expect(screen.getByLabelText("Movies library path")).toHaveValue(
        "/srv/movies",
      );
    });
  });

  it("preserves dirty library path edits until reset", async () => {
    const user = userEvent.setup();
    const { queryClient } = await renderSettingsRoute("/settings/libraries");

    const moviesPath = await screen.findByLabelText("Movies library path");
    await user.clear(moviesPath);
    await user.type(moviesPath, "/draft/movies");

    await act(async () => {
      queryClient.setQueryData([SETTINGS_KEY], {
        error: false,
        data: {
          ...librarySettings(),
          movies_dir: "/srv/movies",
          music_dir: "/srv/music",
        },
      });
    });

    expect(screen.getByLabelText("Movies library path")).toHaveValue(
      "/draft/movies",
    );

    await user.click(
      screen.getByRole("button", { name: "Reset library paths" }),
    );

    expect(screen.getByLabelText("Movies library path")).toHaveValue(
      "/srv/movies",
    );
  });

  it("updates a clean playback settings form when query data changes", async () => {
    const { queryClient } = await renderSettingsRoute("/settings/playback");

    expect(
      await screen.findByLabelText("Server upload bandwidth (Mbps)"),
    ).toHaveValue(20);

    await act(async () => {
      queryClient.setQueryData([PLAYBACK_SETTINGS_KEY], {
        error: false,
        data: {
          settings: playbackSettings({ server_upload_mbps: 25 }),
        },
      });
    });

    await waitFor(() => {
      expect(
        screen.getByLabelText("Server upload bandwidth (Mbps)"),
      ).toHaveValue(25);
    });
  });

  it("preserves dirty playback settings edits until reset", async () => {
    const user = userEvent.setup();
    const { queryClient } = await renderSettingsRoute("/settings/playback");

    const serverUpload = await screen.findByLabelText(
      "Server upload bandwidth (Mbps)",
    );
    await user.clear(serverUpload);
    await user.type(serverUpload, "12.5");

    await act(async () => {
      queryClient.setQueryData([PLAYBACK_SETTINGS_KEY], {
        error: false,
        data: {
          settings: playbackSettings({ server_upload_mbps: 25 }),
        },
      });
    });

    expect(
      screen.getByLabelText("Server upload bandwidth (Mbps)"),
    ).toHaveValue(12.5);

    await user.click(screen.getByRole("button", { name: "Reset" }));

    expect(
      screen.getByLabelText("Server upload bandwidth (Mbps)"),
    ).toHaveValue(25);
  });
});
