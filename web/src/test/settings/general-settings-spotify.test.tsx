import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { stubApi } from "../helpers/api";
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
        "Fills in the albums and artist photos the free services miss, and powers Request Album and Request Track. Leave both blank to skip Spotify.",
      ),
    ).toBeInTheDocument();
    // Both fields keep the same hint, so their inputs stay level.
    for (const label of ["Spotify client ID", "Spotify client secret"]) {
      expect(within(section!).getByLabelText(label)).toHaveAccessibleDescription("Leave blank to clear this value.");
    }
  });
});
