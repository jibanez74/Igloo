import { onlineManager } from "@tanstack/react-query";
import { act, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { stubApi } from "../helpers/api";
import { authUserData, playbackSettings } from "../helpers/fixtures";
import { goOffline } from "../helpers/offline";
import { renderRoute } from "../helpers/render-route";

const generalSettings = {
  tmdb_key: null,
  spotify_client_id: null,
  spotify_client_secret: null,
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

function mockSettingsApi() {
  stubApi(
    {
      "/api/settings/general": { settings: generalSettings },
      "/api/settings/playback": { settings: playbackSettings() },
      "/api/settings": { movies_dir: "", shows_dir: "", music_dir: "" },
      "/api/admin/users": { users: [authUserData({ id: 2, name: "Dana Scully" })] },
      "/api/devices": { devices: [] },
      "/api/user/pin": { pin: null },
      "/api/user/preferences/trailers": { enabled: false, count: 2, source: "both" },
      "/api/tmdb/status": { available: true },
    },
    { user: { is_admin: true }, shell: true },
  );
}

// No loader reads these, so each page answers for its own waiting request.
describe("a Settings page opened without a connection", () => {
  it.each([
    ["/settings", "Loading general settings...", "Spotify (optional backup)"],
    ["/settings/playback", "Loading playback settings...", "Hardware acceleration"],
    ["/settings/libraries", "Loading library settings...", "Music library path"],
    ["/settings/users", "Loading users...", "Dana Scully"],
    ["/settings/account", "Loading devices...", /^No devices connected/],
  ])("%s says %j until the connection is back", async (path, loading, loaded) => {
    mockSettingsApi();
    goOffline();

    await renderRoute(path);

    expect(await screen.findByText(loading)).toBeInTheDocument();
    expect(screen.queryByText("No users found.")).toBeNull();
    expect(screen.queryByText(/^No devices connected/)).toBeNull();

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByText(loaded)).toBeInTheDocument();
    expect(screen.queryByText(loading)).toBeNull();
  });
});
