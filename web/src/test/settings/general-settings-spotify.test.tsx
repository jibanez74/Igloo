import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { albumSearchStatusQueryOpts, spotifyStatusQueryOpts } from "@/lib/query-opts";
import { jsonResponse, stubApi } from "../helpers/api";
import { createTestQueryClient } from "../helpers/render";
import { renderRoute } from "../helpers/render-route";
import { scanStatuses } from "../helpers/scan-status";

const savedSettings = {
  tmdb_key: null,
  spotify_client_id: "client-id",
  spotify_client_secret: "client-secret",
  enable_apple_lookups: true,
  enable_musicbrainz: true,
  musicbrainz_url: "https://musicbrainz.org",
  theaudiodb_key: null,
  fanarttv_key: null,
  enable_watcher: false,
  download_images: false,
  static_dir: "/var/lib/igloo/static",
  transcode_dir: "/var/lib/igloo/transcode",
};

describe("general settings: Spotify", () => {
  it("names Spotify an optional backup and says once what it adds", async () => {
    stubApi(
      {
        "GET /api/settings/general": { settings: savedSettings },
        "/api/notifications/unread-count": { unread_count: 0 },
        "/api/settings/scan": scanStatuses(),
      },
      { user: { is_admin: true } },
    );
    await renderRoute("/settings");

    const heading = await screen.findByRole("heading", { name: "Spotify (optional backup)" });
    const section = heading.closest("section");
    expect(section).not.toBeNull();
    expect(
      within(section!).getByText(
        "Fills in the albums and artist photos the free services miss, finds the albums Request Album cannot find on MusicBrainz, and powers Request Track. Leave both blank to skip Spotify.",
      ),
    ).toBeInTheDocument();
    // Both fields keep the same hint, so their inputs stay level.
    for (const label of ["Spotify client ID", "Spotify client secret"]) {
      expect(within(section!).getByLabelText(label)).toHaveAccessibleDescription("Leave blank to clear this value.");
    }
  });

  it("asks again whether Spotify is available once new credentials are saved", async () => {
    stubApi(
      {
        "GET /api/settings/general": { settings: savedSettings },
        "PUT /api/settings/general": ({ init }) =>
          jsonResponse({
            error: false,
            message: "Settings updated",
            data: { settings: { ...savedSettings, ...JSON.parse(String(init?.body)) }, restart_required: false },
          }),
        "/api/notifications/unread-count": { unread_count: 0 },
        "/api/settings/scan": scanStatuses(),
      },
      { user: { is_admin: true } },
    );
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(spotifyStatusQueryOpts().queryKey, { error: false, data: { available: true } });
    queryClient.setQueryData(albumSearchStatusQueryOpts().queryKey, { error: false, data: { available: true } });
    const user = userEvent.setup();
    await renderRoute("/settings", { queryClient });

    const secret = await screen.findByLabelText("Spotify client secret");
    await user.clear(secret);
    await user.type(secret, "rotated-secret");
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() =>
      expect(queryClient.getQueryState(spotifyStatusQueryOpts().queryKey)?.isInvalidated).toBe(true),
    );
    // Spotify backs up Request Album, so its menu item asks again too.
    expect(queryClient.getQueryState(albumSearchStatusQueryOpts().queryKey)?.isInvalidated).toBe(true);
  });

  it("keeps the Spotify answer when a save leaves the credentials alone", async () => {
    const saves: unknown[] = [];
    stubApi(
      {
        "GET /api/settings/general": { settings: savedSettings },
        "PUT /api/settings/general": ({ init }) => {
          saves.push(JSON.parse(String(init?.body)));
          return jsonResponse({
            error: false,
            message: "Settings updated",
            data: { settings: { ...savedSettings, ...JSON.parse(String(init?.body)) }, restart_required: false },
          });
        },
        "/api/notifications/unread-count": { unread_count: 0 },
        "/api/settings/scan": scanStatuses(),
      },
      { user: { is_admin: true } },
    );
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(spotifyStatusQueryOpts().queryKey, { error: false, data: { available: true } });
    queryClient.setQueryData(albumSearchStatusQueryOpts().queryKey, { error: false, data: { available: true } });
    const user = userEvent.setup();
    await renderRoute("/settings", { queryClient });

    await user.type(await screen.findByLabelText("Transcode directory"), "-new");
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() => expect(saves).toHaveLength(1));
    // Saved: the bar is back from Saving... with nothing left to save. A
    // refused save would keep the edit, and Save enabled.
    await waitFor(() => expect(screen.getByRole("button", { name: "Save settings" })).toBeDisabled());
    expect(queryClient.getQueryState(spotifyStatusQueryOpts().queryKey)?.isInvalidated).toBe(false);
    expect(queryClient.getQueryState(albumSearchStatusQueryOpts().queryKey)?.isInvalidated).toBe(false);
  });
});
