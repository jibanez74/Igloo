import { onlineManager } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { settingsQueryOpts } from "@/lib/query-opts";
import { apiFailure, apiSuccess, deferredResponse, jsonResponse, stubApi } from "../helpers/api";
import { goOffline } from "../helpers/offline";
import { createTestQueryClient } from "../helpers/render";
import { renderRoute } from "../helpers/render-route";
import { musicScanStatus, scanStatuses } from "../helpers/scan-status";
import { BUSY_CONTROL_CLASS } from "@/lib/constants";

// Only the music counts answer; the shows counts fail, and the movie path is
// blank so its tile never renders. Unless a music scan is set up, the scan
// status call fails too and shows its own unavailable notice.
function mockLibrariesFetch({
  musicScanStart,
  saveResponse,
  settingsResponse,
}: {
  /** Makes the music library scannable; answers the request that starts it. */
  musicScanStart?: Promise<Response>;
  /** Answers a save in place of one that never answers. */
  saveResponse?: Promise<Response>;
  /** Answers the settings load in place of the paths below. */
  settingsResponse?: Promise<Response>;
} = {}) {
  const serverError = () =>
    jsonResponse(apiFailure("internal server error"), 500);

  stubApi(
    {
      // A save that never answers: the tests that save are about the time it
      // takes.
      "PUT /api/settings/libraries": () => saveResponse ?? new Promise<Response>(() => {}),
      "POST /api/settings/scan/music": () => musicScanStart ?? serverError(),
      "/api/settings/scan": () =>
        musicScanStart
          ? scanStatuses({ music: musicScanStatus({ state: "completed" }) })
          : serverError(),
      "/api/settings": () =>
        settingsResponse ?? {
          movies_dir: "",
          shows_dir: "/media/shows",
          music_dir: "/media/music",
        },
      "/api/movies/stats": { total_movies: 31 },
      "/api/music/stats": {
        total_albums: 12,
        total_tracks: 140,
        total_musicians: 0,
      },
      "/api/shows/stats": serverError,
    },
    { user: { is_admin: true }, shell: true },
  );
}

describe("library count tiles", () => {
  it("shows an unavailable figure for failed counts and a real zero for an empty one", async () => {
    mockLibrariesFetch();

    await renderRoute("/settings/libraries");

    const shows = await screen.findByLabelText("TV shows library statistics");
    for (const label of ["Shows", "Seasons", "Episodes"]) {
      expect(
        await within(shows).findByText(`${label} count unavailable`),
      ).toBeInTheDocument();
    }
    expect(within(shows).queryByText("0")).not.toBeInTheDocument();

    const music = screen.getByLabelText("Music library statistics");
    expect(await within(music).findByText("12")).toBeInTheDocument();
    expect(within(music).getByText("140")).toBeInTheDocument();
    expect(within(music).getByText("0")).toBeInTheDocument();
    expect(within(music).queryByText(/count unavailable/)).not.toBeInTheDocument();

    expect(screen.queryByLabelText("Movies library statistics")).not.toBeInTheDocument();
  });
});

describe("library count tiles without a connection", () => {
  it("waits with the counts of the saved paths, and shows them once it is back", async () => {
    goOffline();
    mockLibrariesFetch();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(
      settingsQueryOpts().queryKey,
      apiSuccess({
        movies_dir: "/media/movies",
        shows_dir: "/media/shows",
        music_dir: "/media/music",
      }),
    );

    await renderRoute("/settings/libraries", { queryClient });

    for (const count of ["movies", "albums", "episodes"]) {
      expect(await screen.findByText(`Loading ${count} count`)).toBeInTheDocument();
    }
    expect(screen.queryByText(/count unavailable/)).toBeNull();

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByText("31")).toBeInTheDocument();
    expect(await screen.findByText("12")).toBeInTheDocument();
    expect(await screen.findByText("Episodes count unavailable")).toBeInTheDocument();
    expect(screen.queryByText(/^Loading .* count$/)).toBeNull();
  });
});

describe("clearing a library path", () => {
  // The button leaves with the path it cleared, which used to drop focus on
  // the page body.
  it("moves focus to the path field the button emptied", async () => {
    mockLibrariesFetch();
    const user = userEvent.setup();

    await renderRoute("/settings/libraries");

    const path = await screen.findByLabelText("Music library path");
    screen.getByRole("button", { name: "Clear music library path" }).focus();
    await user.keyboard("{Enter}");

    expect(path).toHaveValue("");
    expect(
      screen.queryByRole("button", { name: "Clear music library path" }),
    ).toBeNull();
    expect(path).toHaveFocus();
  });
});

describe("where focus stays in the library form", () => {
  // Enter in a path field submits the form. Disabled for the length of the
  // save, the field dropped the focus it held.
  it("keeps it in the path field whose Enter saved the form", async () => {
    mockLibrariesFetch();
    const user = userEvent.setup();

    await renderRoute("/settings/libraries");

    const path = await screen.findByLabelText("Music library path");
    await user.type(path, "-moved{Enter}");

    await waitFor(() => expect(path).toHaveAttribute("readonly"));
    expect(path).toBeEnabled();
    expect(path).toHaveFocus();
    expect(path).toHaveClass(...BUSY_CONTROL_CLASS.split(" "));
  });

  // Scan disables itself for as long as the scan takes to start and run.
  it("moves it from Scan to the section's heading, and back if the scan cannot start", async () => {
    const start = deferredResponse();
    mockLibrariesFetch({ musicScanStart: start.promise });
    const user = userEvent.setup();

    await renderRoute("/settings/libraries");

    const scan = await screen.findByRole("button", { name: "Scan music library" });
    await waitFor(() => expect(scan).toBeEnabled());
    scan.focus();
    await user.keyboard("{Enter}");

    await waitFor(() => expect(scan).toBeDisabled());
    expect(screen.getByRole("heading", { name: "Music library" })).toHaveFocus();

    start.resolve(jsonResponse(apiFailure("internal_error"), 500));
    await waitFor(() => expect(scan).toBeEnabled());
    expect(scan).toHaveFocus();
  });
});

describe("starting a scan", () => {
  it.each([
    ["Music library scan started", "Music library scan started."],
    [
      "Music library scan queued",
      "Music library scan queued. It starts once the library watcher has applied its changes.",
    ],
  ])("reports the server's %j as %j", async (serverMessage, shown) => {
    mockLibrariesFetch({
      musicScanStart: jsonResponse({ error: false, message: serverMessage }),
    });
    const user = userEvent.setup();

    await renderRoute("/settings/libraries");

    const scan = await screen.findByRole("button", { name: "Scan music library" });
    await waitFor(() => expect(scan).toBeEnabled());
    await user.click(scan);

    expect(await screen.findByText(shown)).toBeInTheDocument();
  });
});

describe("library path errors", () => {
  it.each([
    ["movies directory does not exist", "Movies library path"],
    ["shows directory is not readable", "TV shows library path"],
    ["music directory does not exist", "Music library path"],
  ])("puts the server's %j on the %s field", async (message, field) => {
    mockLibrariesFetch({ saveResponse: jsonResponse(apiFailure(message), 400) });
    const user = userEvent.setup();

    await renderRoute("/settings/libraries");
    const path = await screen.findByLabelText("Music library path");
    await user.type(path, "-moved{Enter}");

    await waitFor(() =>
      expect(screen.getByLabelText(field)).toHaveAttribute("aria-invalid", "true"),
    );
    expect(screen.getByText(message)).toBeInTheDocument();
    const others = ["Movies library path", "TV shows library path", "Music library path"]
      .filter(label => label !== field);
    for (const label of others) {
      expect(screen.getByLabelText(label)).not.toHaveAttribute("aria-invalid", "true");
    }
  });

  it("says the settings are unavailable when they fail to load", async () => {
    mockLibrariesFetch({
      settingsResponse: jsonResponse(apiFailure("database is locked"), 500),
    });

    await renderRoute("/settings/libraries");

    expect(await screen.findByText("Library settings unavailable")).toBeInTheDocument();
    expect(screen.queryByLabelText("Music library path")).not.toBeInTheDocument();
  });
});
