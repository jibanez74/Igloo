import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { deferredResponse, jsonResponse, stubApi } from "../helpers/api";
import { renderRoute } from "../helpers/render-route";
import { scanStatuses } from "../helpers/scan-status";

const savedSettings = {
  tmdb_key: null,
  spotify_client_id: null,
  spotify_client_secret: null,
  enable_apple_lookups: true,
  enable_musicbrainz: true,
  musicbrainz_url: "https://musicbrainz.org",
  enable_watcher: false,
  download_images: false,
  static_dir: "/var/lib/igloo/static",
  transcode_dir: "/var/lib/igloo/transcode",
};

const URL_HINT =
  "Advanced: the address of a MusicBrainz mirror to read instead of https://musicbrainz.org. A mirror is read without the one-second spacing.";

function mockGeneralSettings(refusal?: string, answer?: Promise<Response>) {
  const saves: Record<string, unknown>[] = [];
  stubApi(
    {
      "PUT /api/settings/general": ({ init }) => {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>;
        saves.push(body);
        if (refusal) return jsonResponse({ error: true, message: refusal }, 400);
        if (answer) return answer;
        const url = String(body.musicbrainz_url).replace(/\/$/, "");
        return jsonResponse({
          error: false,
          message: "Settings updated",
          data: {
            settings: { ...savedSettings, ...body, musicbrainz_url: url },
            restart_required: false,
          },
        });
      },
      "GET /api/settings/general": { settings: savedSettings },
      "/api/notifications/unread-count": { unread_count: 0 },
      "/api/settings/scan": scanStatuses(),
    },
    { user: { is_admin: true } },
  );
  return saves;
}

describe("general settings: MusicBrainz", () => {
  it("saves the switch and a mirror, and takes the server's stored form back", async () => {
    // Answered once the form shows the optimistic copy, as over a network.
    const save = deferredResponse();
    const saves = mockGeneralSettings(undefined, save.promise);
    const user = userEvent.setup();
    await renderRoute("/settings");

    const lookups = await screen.findByRole("switch", { name: "MusicBrainz lookups" });
    expect(lookups).toBeChecked();
    const field = screen.getByLabelText("MusicBrainz server");
    expect(field).toHaveValue("https://musicbrainz.org");
    expect(field).toHaveAttribute("inputmode", "url");
    expect(field).toHaveAccessibleDescription(URL_HINT);

    await user.click(lookups);
    await user.clear(field);
    await user.type(field, "http://mirror.lan:5000/");
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() => expect(saves).toHaveLength(1));
    expect(saves[0]).toMatchObject({ enable_musicbrainz: false, musicbrainz_url: "http://mirror.lan:5000/" });
    await waitFor(() => expect(field).toHaveAttribute("readonly"));
    save.resolve(
      jsonResponse({
        error: false,
        message: "Settings updated",
        data: {
          settings: { ...savedSettings, enable_musicbrainz: false, musicbrainz_url: "http://mirror.lan:5000" },
          restart_required: false,
        },
      }),
    );
    // The form follows the settings the server stored, without the slash.
    await waitFor(() => expect(screen.getByLabelText("MusicBrainz server")).toHaveValue("http://mirror.lan:5000"));
    expect(screen.getByRole("switch", { name: "MusicBrainz lookups" })).not.toBeChecked();
  });

  it("refuses an address that is not http or https before saving", async () => {
    const saves = mockGeneralSettings();
    const user = userEvent.setup();
    await renderRoute("/settings");

    const field = await screen.findByLabelText("MusicBrainz server");
    for (const value of ["musicbrainz.org", "ftp://musicbrainz.org", "https://musicbrainz.org/?q=1"]) {
      await user.clear(field);
      await user.type(field, value);
      await user.click(screen.getByRole("button", { name: "Save settings" }));

      expect(field).toHaveFocus();
      expect(field).toHaveAttribute("aria-invalid", "true");
      expect(field).toHaveAccessibleDescription(`${URL_HINT} MusicBrainz URL must be an http or https address.`);
    }
    expect(saves).toHaveLength(0);

    await user.type(field, "x");
    expect(field).not.toHaveAttribute("aria-invalid", "true");
  });

  it("marks the field the server refused", async () => {
    mockGeneralSettings("MusicBrainz URL must be an http or https address");
    const user = userEvent.setup();
    await renderRoute("/settings");

    const field = await screen.findByLabelText("MusicBrainz server");
    await user.type(field, "/mb");
    await user.click(screen.getByRole("button", { name: "Save settings" }));

    await waitFor(() => expect(field).toHaveAttribute("aria-invalid", "true"));
    expect(field).toHaveValue("https://musicbrainz.org/mb");
  });
});
