import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import {
  ALBUM_DETAILS_KEY,
  MOVIES_LIBRARY_KEY,
  SHOW_DETAILS_KEY,
} from "@/lib/constants";
import { generalSettingsQueryOpts } from "@/lib/query-opts";
import {
  apiFailure,
  apiSuccess,
  deferredResponse,
  jsonResponse,
  stubApi,
  type StubApiRoute,
} from "../helpers/api";
import { createTestQueryClient } from "../helpers/render";
import { renderRoute } from "../helpers/render-route";
import { goOffline } from "../helpers/offline";
import { BUSY_CONTROL_CLASS } from "@/lib/constants";

const showSuccess = vi.hoisted(() => vi.fn());
vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  showSuccess,
}));

const savedSettings = {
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

function mockGeneralSettings(
  saveResponse?: Promise<Response>,
  {
    restartRequired = false,
    load = { settings: savedSettings },
  }: { restartRequired?: boolean; load?: StubApiRoute } = {},
) {
  const saves: Record<string, unknown>[] = [];
  stubApi(
    {
      "PUT /api/settings/general": ({ init }) => {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
        saves.push(body);
        if (saveResponse) return saveResponse;
        return jsonResponse({
          error: false,
          message: "Settings updated",
          data: {
            settings: { ...savedSettings, ...body, tmdb_key: null },
            restart_required: restartRequired,
          },
        });
      },
      "GET /api/settings/general": load,
    },
    { user: { is_admin: true }, shell: true },
  );
  return saves;
}

// Cached pages that show library artwork, which a save that stops serving
// the downloaded copies must send back to the server.
const artworkQueryKeys = [
  [MOVIES_LIBRARY_KEY, "seeded"],
  [SHOW_DETAILS_KEY, 1],
  [ALBUM_DETAILS_KEY, 1],
  ["person", 6384],
];

function seedArtworkQueries(queryClient: QueryClient) {
  for (const queryKey of artworkQueryKeys) {
    queryClient.setQueryData(queryKey, apiSuccess({}));
  }
}

function invalidatedArtworkQueries(queryClient: QueryClient) {
  return artworkQueryKeys.filter(
    queryKey => queryClient.getQueryState(queryKey)?.isInvalidated,
  );
}

describe("general settings: download images", () => {
  it("asks before a save that turns downloads off, since it deletes them", async () => {
    const saves = mockGeneralSettings();
    const user = userEvent.setup();
    const { queryClient } = await renderRoute("/settings");
    seedArtworkQueries(queryClient);

    const downloads = await screen.findByRole("switch", {
      name: "Download images",
    });
    expect(downloads).toHaveAccessibleDescription(/deletes the saved images/);
    await user.click(downloads);
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete downloaded images?",
    });
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    });
    expect(saves).toHaveLength(0);
    expect(downloads).toHaveAttribute("aria-checked", "false");
    expect(invalidatedArtworkQueries(queryClient)).toEqual([]);
    // Focus goes back to what opened the dialog.
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Save settings" }),
      ).toHaveFocus();
    });

    await user.click(screen.getByRole("button", { name: "Save settings" }));
    await user.click(
      within(
        await screen.findByRole("alertdialog", {
          name: "Delete downloaded images?",
        }),
      ).getByRole("button", { name: "Delete images" }),
    );

    await waitFor(() => {
      expect(saves).toHaveLength(1);
    });
    expect(saves[0]).toMatchObject({ download_images: false });
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    });
    // The cached pages still hold URLs of copies the server stopped serving.
    expect(invalidatedArtworkQueries(queryClient)).toEqual(artworkQueryKeys);
    // The saved form disables Save, so focus lands on the switch instead.
    expect(screen.getByRole("button", { name: "Save settings" })).toBeDisabled();
    await waitFor(() => {
      expect(downloads).toHaveFocus();
    });
  });

  it("gives the reader the page back when the confirmed save fails offline", async () => {
    mockGeneralSettings();
    const user = userEvent.setup();
    await renderRoute("/settings");

    await user.click(await screen.findByRole("switch", { name: "Download images" }));
    await user.click(screen.getByRole("button", { name: "Save settings" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Delete downloaded images?" });
    vi.stubGlobal("fetch", vi.fn(async () => jsonResponse(apiFailure("offline"), 503)));
    goOffline();
    await user.click(within(dialog).getByRole("button", { name: "Delete images" }));

    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Save settings" })).toHaveFocus(),
    );
  });

  it("saves other changes without asking", async () => {
    const saves = mockGeneralSettings();
    const user = userEvent.setup();
    const { queryClient } = await renderRoute("/settings");
    seedArtworkQueries(queryClient);

    await user.click(
      await screen.findByRole("switch", { name: "Library watcher" }),
    );
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() => {
      expect(saves).toHaveLength(1);
    });
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(saves[0]).toMatchObject({ download_images: true });
    expect(invalidatedArtworkQueries(queryClient)).toEqual([]);
  });

  it("refreshes artwork pages after moving the static directory", async () => {
    const saves = mockGeneralSettings();
    const user = userEvent.setup();
    const { queryClient } = await renderRoute("/settings");
    seedArtworkQueries(queryClient);

    const staticDir = await screen.findByLabelText("Static directory");
    await user.clear(staticDir);
    await user.type(staticDir, "/srv/igloo/static");
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() => {
      expect(saves).toHaveLength(1);
    });
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    await waitFor(() => {
      expect(invalidatedArtworkQueries(queryClient)).toEqual(artworkQueryKeys);
    });
  });

  // Enter in a field submits the form. Disabled for the length of the save,
  // the field dropped the focus it held, in every browser.
  it("keeps focus in the field whose Enter saved the form", async () => {
    const save = deferredResponse();
    const saves = mockGeneralSettings(save.promise);
    const user = userEvent.setup();
    await renderRoute("/settings");

    const field = await screen.findByLabelText("Static directory");
    await user.type(field, "-moved{Enter}");

    await waitFor(() => expect(saves).toHaveLength(1));
    await waitFor(() => expect(field).toHaveAttribute("readonly"));
    expect(field).toBeEnabled();
    expect(field).toHaveFocus();
    expect(field).toHaveClass(...BUSY_CONTROL_CLASS.split(" "));
    // Enter again while the save runs starts no second one.
    await user.keyboard("{Enter}");
    expect(saves).toHaveLength(1);

    save.resolve(
      jsonResponse({
        error: false,
        message: "Settings updated",
        data: {
          settings: { ...savedSettings, ...saves[0], tmdb_key: null },
          restart_required: false,
        },
      }),
    );
    await waitFor(() => expect(field).not.toHaveAttribute("readonly"));
    expect(field).toHaveFocus();
    expect(field).not.toHaveClass(BUSY_CONTROL_CLASS.split(" ")[0]);
  });

  // The message is in the Save bar's status line; the field it is about has
  // to point at it, or focus lands on an invalid field that says nothing.
  it.each([
    ["Static directory", "Transcode directory"],
    ["Transcode directory", "Static directory"],
  ])("ties a missing %s's message to its field", async (label, other) => {
    const saves = mockGeneralSettings();
    const user = userEvent.setup();
    await renderRoute("/settings");

    const field = await screen.findByLabelText(label);
    expect(field).toBeRequired();
    expect(field).toHaveAttribute("aria-required", "true");
    expect(field).not.toHaveAttribute("aria-invalid");
    await user.clear(field);
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    expect(saves).toEqual([]);
    expect(field).toHaveFocus();
    expect(field).toHaveAttribute("aria-invalid", "true");
    expect(field).toHaveAccessibleDescription(
      `The server must be able to write to this directory. ${label} is required.`,
    );
    // The other field is not described by a message that is not about it.
    expect(screen.getByLabelText(other)).toHaveAccessibleDescription(
      "The server must be able to write to this directory.",
    );
    expect(screen.getByLabelText(other)).not.toHaveAttribute("aria-invalid");
  });

  it("says when a save needs a restart to apply everywhere", async () => {
    mockGeneralSettings(undefined, { restartRequired: true });
    const user = userEvent.setup();
    await renderRoute("/settings");

    await user.type(await screen.findByLabelText("Transcode directory"), "-new");
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() =>
      expect(showSuccess).toHaveBeenCalledWith(
        "Settings saved",
        "Restart Igloo to apply service and path changes everywhere.",
      ),
    );
  });

  it("shows an error card when the settings cannot load", async () => {
    mockGeneralSettings(undefined, {
      load: () => jsonResponse(apiFailure("Database is locked"), 500),
    });
    await renderRoute("/settings");

    expect(await screen.findByText("Settings unavailable")).toBeInTheDocument();
    expect(screen.getByText("Failed to load general settings.")).toBeInTheDocument();
    expect(screen.queryByLabelText("Static directory")).not.toBeInTheDocument();
  });
});

describe("general settings: a refused save", () => {
  it("keeps the edits and marks the directory the server refused", async () => {
    // Answered once the form shows the optimistic copy, as over a network.
    const save = deferredResponse();
    const saves = mockGeneralSettings(save.promise);
    const user = userEvent.setup();
    await renderRoute("/settings");

    const staticDir = await screen.findByLabelText("Static directory");
    const clientId = screen.getByLabelText("Spotify client ID");
    await user.type(clientId, "new-client");
    await user.type(staticDir, "/unreadable");
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() => expect(saves).toHaveLength(1));
    await waitFor(() => expect(staticDir).toHaveAttribute("readonly"));
    save.resolve(
      jsonResponse(apiFailure("static directory is not accessible"), 400),
    );
    await waitFor(() => expect(staticDir).not.toHaveAttribute("readonly"));
    await waitFor(() => expect(staticDir).toHaveAttribute("aria-invalid", "true"));
    expect(staticDir).toHaveAccessibleDescription(
      "The server must be able to write to this directory. static directory is not accessible",
    );
    expect(staticDir).toHaveValue(`${savedSettings.static_dir}/unreadable`);
    expect(clientId).toHaveValue("new-client");
    expect(screen.getByRole("button", { name: "Save settings" })).toBeEnabled();

    // Editing the field clears its mark, as with the form's own validation.
    await user.type(staticDir, "x");
    expect(staticDir).not.toHaveAttribute("aria-invalid", "true");
  });

  it("follows a later server change once the refused edits are reset", async () => {
    mockGeneralSettings(
      jsonResponse(apiFailure("static directory is not accessible"), 400),
    );
    const queryClient = createTestQueryClient();
    const user = userEvent.setup();
    await renderRoute("/settings", { queryClient });

    const staticDir = await screen.findByLabelText("Static directory");
    await user.type(staticDir, "/unreadable");
    await user.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(staticDir).toHaveAttribute("aria-invalid", "true"));
    await user.click(screen.getByRole("button", { name: "Reset" }));
    expect(staticDir).toHaveValue(savedSettings.static_dir);

    act(() => {
      queryClient.setQueryData(
        generalSettingsQueryOpts().queryKey,
        apiSuccess({ settings: { ...savedSettings, static_dir: "/srv/igloo/static" } }),
      );
    });

    await waitFor(() => expect(staticDir).toHaveValue("/srv/igloo/static"));
  });

  it("marks the transcode directory when the server refuses it", async () => {
    mockGeneralSettings(
      jsonResponse(apiFailure("transcode directory is not writable"), 400),
    );
    const user = userEvent.setup();
    await renderRoute("/settings");

    const transcodeDir = await screen.findByLabelText("Transcode directory");
    await user.type(transcodeDir, "/readonly");
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() => expect(transcodeDir).toHaveAttribute("aria-invalid", "true"));
    expect(screen.getByLabelText("Static directory")).not.toHaveAttribute("aria-invalid");
  });
});
