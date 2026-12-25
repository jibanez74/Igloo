import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import DevicesCard from "@/components/settings/DevicesCard";
import type { DeviceType } from "@/types/devices";
import { renderWithQueryClient } from "../helpers/render";
import { apiFailure, apiSuccess, deferred } from "../helpers/api";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";
import { goOffline } from "../helpers/offline";

const getDevicesMock = vi.fn();
const renameDeviceMock = vi.fn();
const revokeDeviceMock = vi.fn();
const showSuccessMock = vi.fn();
const showActionFailedMock = vi.fn();

vi.mock("@/lib/api", () => ({
  apiRequest: (endpoint: string) =>
    endpoint === "/api/devices"
      ? getDevicesMock()
      : Promise.reject(new Error(`unexpected ${endpoint}`)),
  renameDevice: (...args: unknown[]) => renameDeviceMock(...args),
  revokeDevice: (...args: unknown[]) => revokeDeviceMock(...args),
}));

vi.mock("@/lib/toast-helpers", () => ({
  showSuccess: (...args: unknown[]) => showSuccessMock(...args),
  showActionFailed: (...args: unknown[]) => showActionFailedMock(...args),
}));

function device(overrides: Partial<DeviceType> = {}): DeviceType {
  return {
    id: 1,
    name: "Living Room TV",
    platform: "android_tv",
    app_version: "1.0.0",
    created_at: "2026-07-01 10:00:00",
    last_used_at: "2026-07-05 20:00:00",
    ...overrides,
  };
}

function serveDevices(...devices: DeviceType[]) {
  getDevicesMock.mockResolvedValue(apiSuccess({ devices }));
}

function renderCard() {
  const user = userEvent.setup();
  renderWithQueryClient(<DevicesCard />);
  return user;
}

type User = ReturnType<typeof userEvent.setup>;

// Returns the Revoke button it pressed and the confirmation it opened.
async function openRevoke(user: User) {
  const revoke = await screen.findByRole("button", {
    name: "Revoke Living Room TV",
  });
  await user.click(revoke);
  return { revoke, dialog: await screen.findByRole("alertdialog") };
}

// Opens the inline rename of the first device and clears its name.
async function openRename(user: User) {
  await user.click(
    await screen.findByRole("button", { name: "Rename Living Room TV" }),
  );
  const input = screen.getByRole("textbox", {
    name: "New name for Living Room TV",
  });
  await user.clear(input);
  return input;
}

// A rename the test answers itself.
function holdRename() {
  let finishRename: (value: unknown) => void = () => {};
  renameDeviceMock.mockReturnValue(
    new Promise(resolve => {
      finishRename = resolve;
    }),
  );
  return (value: unknown) => finishRename(value);
}

describe("DevicesCard", () => {
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  it("dates a device by the UTC day the server recorded, not local time", async () => {
    // 23:30 UTC on July 5th is already July 6th in Tokyo; read as local
    // time it would stay on the 5th.
    vi.stubEnv("TZ", "Asia/Tokyo");
    serveDevices(device({ last_used_at: "2026-07-05 23:30:00" }));

    renderCard();

    const lastUsed = new Date(Date.UTC(2026, 6, 5, 23, 30)).toLocaleDateString();
    expect(await screen.findByText(/Last used/)).toHaveTextContent(
      `Last used ${lastUsed}`,
    );
  });

  it("shows an empty state when no devices are paired", async () => {
    serveDevices();

    renderCard();

    expect(
      await screen.findByText(/No devices connected/),
    ).toBeInTheDocument();
  });

  it("lists devices with accessible rename and revoke buttons", async () => {
    serveDevices(device(), device({ id: 2, name: "Pixel", platform: "android" }));

    renderCard();

    expect(await screen.findByRole("list")).toBeInTheDocument();
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
    expect(
      screen.getByRole("button", { name: "Revoke Living Room TV" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Rename Pixel" }),
    ).toBeInTheDocument();
  });

  it("shows the platform with the app version when one is reported", async () => {
    serveDevices(
      device(),
      device({ id: 2, name: "Pixel", platform: "android", app_version: null }),
    );

    renderCard();

    expect(await screen.findByText("android_tv · 1.0.0")).toBeInTheDocument();
    // A device without a reported version shows just the platform.
    expect(screen.getByText("android")).toBeInTheDocument();
  });

  it("revokes a device after confirmation", async () => {
    serveDevices(device());
    revokeDeviceMock.mockResolvedValue({ error: false, message: "Device revoked" });
    const user = renderCard();

    const { dialog } = await openRevoke(user);
    expect(dialog).toHaveAccessibleName("Revoke Living Room TV?");

    await user.click(screen.getByRole("button", { name: "Revoke" }));

    await waitFor(() => {
      expect(revokeDeviceMock).toHaveBeenCalledWith(1);
    });
    await waitFor(() => {
      expect(showSuccessMock).toHaveBeenCalledWith("Device revoked");
    });
  });

  it("holds the confirmation while the revoke runs, even offline, and keeps it after a refusal", async () => {
    serveDevices(device());
    const held = deferred<ReturnType<typeof apiFailure>>();
    revokeDeviceMock.mockReturnValue(held.promise);
    const user = renderCard();

    await openRevoke(user);
    const dialog = screen.getByRole("alertdialog");
    goOffline();
    await user.click(screen.getByRole("button", { name: "Revoke" }));
    await expectDialogHeld(user, dialog, "Revoking...");
    expect(revokeDeviceMock).toHaveBeenCalledOnce();

    held.resolve(apiFailure("something went wrong"));
    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "revoke device",
        expect.objectContaining(apiFailure("something went wrong")),
      );
    });
    expect(showSuccessMock).not.toHaveBeenCalled();
    await expectDialogReleased(dialog, "Revoke");
  });

  it("renames a device inline", async () => {
    serveDevices(device());
    renameDeviceMock.mockResolvedValue({ error: false, message: "Device renamed" });
    const user = renderCard();

    await user.type(await openRename(user), "Bedroom TV");
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(renameDeviceMock).toHaveBeenCalledWith(1, "Bedroom TV");
    });
  });

  // Closing these must not drop focus on the page body: the Revoke button's
  // ref must still be attached when the dialog looks for it, and the inline
  // form must hand focus on when it unmounts.
  describe("where focus goes afterwards", () => {
    const renameButton = () =>
      screen.getByRole("button", { name: "Rename Living Room TV" });

    beforeEach(() => {
      serveDevices(device(), device({ id: 2, name: "Bedroom TV" }));
    });

    it("returns to Revoke when the confirmation is cancelled", async () => {
      const user = renderCard();

      const { revoke } = await openRevoke(user);
      await user.click(screen.getByRole("button", { name: "Cancel" }));

      await waitFor(() => expect(revoke).toHaveFocus());
    });

    it("moves to the Devices heading once the device is gone", async () => {
      revokeDeviceMock.mockResolvedValue({ error: false, message: "Device revoked" });
      const user = renderCard();

      await openRevoke(user);
      // From here the server no longer lists the device.
      serveDevices(device({ id: 2, name: "Bedroom TV" }));
      await user.click(screen.getByRole("button", { name: "Revoke" }));

      await waitFor(() =>
        expect(screen.getByRole("heading", { name: "Devices" })).toHaveFocus(),
      );
      // The row left with the save, not with the list's next refetch.
      expect(
        screen.queryByRole("button", { name: "Revoke Living Room TV" }),
      ).toBeNull();
    });

    it("returns to Rename when the inline form is cancelled", async () => {
      const user = renderCard();

      await user.click(await screen.findByRole("button", { name: "Rename Living Room TV" }));
      await user.click(screen.getByRole("button", { name: "Cancel" }));

      await waitFor(() => expect(renameButton()).toHaveFocus());
    });

    it("cancels the rename on Escape and returns to Rename", async () => {
      const user = renderCard();

      await user.click(await screen.findByRole("button", { name: "Rename Living Room TV" }));
      await user.type(
        screen.getByRole("textbox", { name: "New name for Living Room TV" }),
        " 2{Escape}",
      );

      expect(screen.queryByRole("textbox")).toBeNull();
      expect(renameDeviceMock).not.toHaveBeenCalled();
      await waitFor(() => expect(renameButton()).toHaveFocus());
    });

    it("returns to Rename, under its new name, after a save", async () => {
      renameDeviceMock.mockResolvedValue({ error: false, message: "Device renamed" });
      const user = renderCard();

      const input = await openRename(user);
      serveDevices(device({ name: "Den TV" }), device({ id: 2, name: "Bedroom TV" }));
      await user.type(input, "Den TV{Enter}");

      await waitFor(() =>
        expect(
          screen.getByRole("button", { name: "Rename Den TV" }),
        ).toHaveFocus(),
      );
    });

    // The save must not pull focus back to Rename whenever it finishes.
    it("leaves focus where the reader moved it while the rename saved", async () => {
      const finishRename = holdRename();
      const user = renderCard();

      await user.type(await openRename(user), "Den TV{Enter}");
      const elsewhere = screen.getByRole("button", { name: "Revoke Bedroom TV" });
      elsewhere.focus();
      finishRename({ error: false, message: "Device renamed" });

      await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
      expect(elsewhere).toHaveFocus();
    });

    // Save disables itself while it saves; a real browser then drops focus
    // on the page body, and a failed save must not leave it there.
    it("moves from Save to the name while it saves, and stays if that fails", async () => {
      const finishRename = holdRename();
      const user = renderCard();

      const input = await openRename(user);
      await user.type(input, "Den TV");
      screen.getByRole("button", { name: "Save" }).focus();
      await user.keyboard("{Enter}");

      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Saving..." })).toBeDisabled(),
      );
      expect(input).toHaveFocus();

      finishRename(apiFailure("boom", 500));
      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Save" })).toBeEnabled(),
      );
      expect(input).toHaveFocus();
    });
  });

  it("words list errors itself instead of echoing the client's canned text", async () => {
    getDevicesMock.mockResolvedValue(
      apiFailure("500 - A network error occurred while processing your request.", 500),
    );

    renderCard();

    const error = await screen.findByRole("alert");
    expect(error).toHaveTextContent("Couldn’t load your devices.");
    expect(error).not.toHaveTextContent(/network error/);
  });

  it("leaves another device's rename open when an earlier one is answered", async () => {
    serveDevices(device(), device({ id: 2, name: "Pixel", platform: "android" }));
    const finishRename = holdRename();
    const user = renderCard();

    await user.type(await openRename(user), "Den TV{Enter}");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await user.click(screen.getByRole("button", { name: "Rename Pixel" }));
    const input = screen.getByRole("textbox", { name: "New name for Pixel" });
    await user.type(input, " 9");
    // One rename at a time, so an older one cannot land after a newer one.
    expect(screen.getByRole("button", { name: "Saving..." })).toBeDisabled();

    finishRename({ error: false });
    await waitFor(() => expect(showSuccessMock).toHaveBeenCalledWith("Device renamed"));

    expect(input).toBeInTheDocument();
    expect(input).toHaveValue("Pixel 9");
    expect(await screen.findByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("keeps a name typed in the same device's reopened rename", async () => {
    serveDevices(device());
    const finishRename = holdRename();
    const user = renderCard();

    await user.type(await openRename(user), "Den TV{Enter}");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    const input = await openRename(user);
    await user.type(input, "Attic TV");

    finishRename({ error: false });
    await waitFor(() => expect(showSuccessMock).toHaveBeenCalledWith("Device renamed"));

    expect(await screen.findByRole("button", { name: "Save" })).toBeEnabled();
    expect(input).toBeInTheDocument();
    expect(input).toHaveValue("Attic TV");
  });
});
