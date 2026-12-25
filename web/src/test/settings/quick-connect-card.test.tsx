import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import QuickConnectApproveCard from "@/components/settings/QuickConnectApproveCard";
import { DEVICES_KEY } from "@/lib/constants";
import { forgetEndedSession } from "@/lib/session";
import type { DeviceType } from "@/types/devices";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import { apiFailure, apiSuccess } from "../helpers/api";
import { devicesQueryOpts } from "@/lib/query-opts";
import { goOffline } from "../helpers/offline";

const lookupQuickConnectMock = vi.fn();
const approveQuickConnectMock = vi.fn();
const getDevicesMock = vi.fn();
const showSuccessMock = vi.fn();
const showActionFailedMock = vi.fn();

vi.mock("@/lib/api", () => ({
  lookupQuickConnect: (...args: unknown[]) => lookupQuickConnectMock(...args),
  approveQuickConnect: (...args: unknown[]) => approveQuickConnectMock(...args),
  apiRequest: (endpoint: string) =>
    endpoint === "/api/devices"
      ? getDevicesMock()
      : Promise.reject(new Error(`unexpected ${endpoint}`)),
}));

vi.mock("@/lib/toast-helpers", () => ({
  showSuccess: (...args: unknown[]) => showSuccessMock(...args),
  showActionFailed: (...args: unknown[]) => showActionFailedMock(...args),
}));

const PENDING_DEVICE = {
  device_name: "Living Room TV",
  platform: "android_tv",
  app_version: "1.0.0",
};

function makeDevice(id: number, name: string): DeviceType {
  return {
    id,
    name,
    platform: "android_tv",
    app_version: "1.0.0",
    created_at: "2026-07-13 12:00:00",
    last_used_at: "2026-07-13 12:00:00",
  };
}

function devicesResponse(devices: DeviceType[]) {
  return apiSuccess({ devices });
}

function renderCard() {
  const queryClient = createTestQueryClient();

  renderWithQueryClient(
    <QuickConnectApproveCard />,
    { queryClient },
  );

  return queryClient;
}

// userEvent and RTL's waitFor deadlock under vitest fake timers, so the
// fake-timer tests drive the form with synchronous fireEvent and advance
// timers explicitly.
async function flushAsync(ms = 0) {
  await act(async () => {
    // A refetch fired by the last advanced timer resolves in microtasks
    // that land after it; a trailing advance keeps us inside the same act
    // while they propagate through React Query's notifier.
    await vi.advanceTimersByTimeAsync(ms);
    await vi.advanceTimersByTimeAsync(50);
  });
}

async function submitCodeAndConfirm() {
  fireEvent.change(
    screen.getByRole("textbox", { name: "Quick Connect code" }),
    { target: { value: "XK4T7P" } },
  );
  fireEvent.click(screen.getByRole("button", { name: "Continue" }));
  await flushAsync();

  fireEvent.click(screen.getByRole("button", { name: "Approve device" }));
  await flushAsync();
}

describe("QuickConnectApproveCard", () => {
  beforeEach(() => {
    lookupQuickConnectMock.mockResolvedValue(apiSuccess(PENDING_DEVICE));
    approveQuickConnectMock.mockResolvedValue({
      error: false,
      message: "Device approved. It will finish signing in shortly.",
    });
    getDevicesMock.mockResolvedValue(devicesResponse([]));
  });

  it("labels the code input accessibly", () => {
    renderCard();

    expect(
      screen.getByRole("textbox", { name: "Quick Connect code" }),
    ).toBeInTheDocument();
  });

  it("uppercases input and shows the pending device before approving", async () => {
    const user = userEvent.setup();
    renderCard();

    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    await user.type(input, "xk4t7p");
    expect(input).toHaveValue("XK4T7P");

    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(lookupQuickConnectMock).toHaveBeenCalledWith("XK4T7P");
    // Nothing is approved until the user confirms the device details.
    expect(approveQuickConnectMock).not.toHaveBeenCalled();

    const heading = await screen.findByRole("heading", {
      name: "Approve this device?",
    });
    expect(heading).toHaveFocus();
    expect(screen.getByText("Living Room TV")).toBeInTheDocument();
    expect(screen.getByText("android_tv")).toBeInTheDocument();
    expect(screen.getByText("1.0.0")).toBeInTheDocument();
  });

  it("returns to the code input with the code preserved when going back", async () => {
    const user = userEvent.setup();
    renderCard();

    await user.type(
      screen.getByRole("textbox", { name: "Quick Connect code" }),
      "XK4T7P",
    );
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await screen.findByRole("heading", { name: "Approve this device?" });

    await user.click(screen.getByRole("button", { name: "Back" }));

    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    expect(input).toHaveValue("XK4T7P");
    expect(input).toHaveFocus();
    expect(approveQuickConnectMock).not.toHaveBeenCalled();
  });

  // The approval waits on a fresh device list first. A sign-out (and the next
  // reader signing in) meanwhile must not send it: it would go out with the
  // next reader's cookie and pair the device to their account.
  it("does not send the approval once the session ended while the device list loaded", async () => {
    let releaseDevices: (value: unknown) => void = () => {};
    renderCard();
    getDevicesMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          releaseDevices = resolve;
        }),
    );

    fireEvent.change(
      screen.getByRole("textbox", { name: "Quick Connect code" }),
      { target: { value: "XK4T7P" } },
    );
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    fireEvent.click(await screen.findByRole("button", { name: "Approve device" }));
    await waitFor(() => expect(getDevicesMock).toHaveBeenCalled());

    forgetEndedSession();
    await act(async () => {
      releaseDevices(devicesResponse([]));
    });
    await act(async () => {});

    expect(approveQuickConnectMock).not.toHaveBeenCalled();
    expect(showActionFailedMock).not.toHaveBeenCalled();
  });

  it("approves after confirmation and reports the device once it connects", async () => {
    vi.useFakeTimers();
    const queryClient = renderCard();

    // A device the user already had, so the new row is detected by id.
    const existing = makeDevice(1, "Old Phone");
    queryClient.setQueryData([DEVICES_KEY], devicesResponse([existing]));
    getDevicesMock.mockResolvedValue(devicesResponse([existing]));

    await submitCodeAndConfirm();

    expect(approveQuickConnectMock).toHaveBeenCalledWith("XK4T7P");
    expect(screen.getByRole("status")).toHaveTextContent(
      /Waiting for Living Room TV to finish signing in/,
    );

    // First poll still only sees the old device.
    await flushAsync(2000);
    expect(screen.getByRole("status")).toHaveTextContent(/Waiting for/);

    // The device redeems its code and shows up on the next poll.
    getDevicesMock.mockResolvedValue(
      devicesResponse([existing, makeDevice(2, "Living Room TV")]),
    );
    await flushAsync(2000);

    expect(screen.getByRole("status")).toHaveTextContent(
      "Living Room TV is connected",
    );
    expect(showSuccessMock).toHaveBeenCalledWith(
      "Device connected",
      "Living Room TV is now signed in.",
    );

    // Pairing another device resets the card to the code input.
    fireEvent.click(screen.getByRole("button", { name: "Pair another device" }));
    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    expect(input).toHaveValue("");
    expect(input).toHaveFocus();
  });

  it("does not report prior uncached devices as newly connected", async () => {
    vi.useFakeTimers();
    renderCard();

    const existing = makeDevice(1, "Old Phone");
    getDevicesMock.mockResolvedValue(devicesResponse([existing]));

    await submitCodeAndConfirm();

    expect(approveQuickConnectMock).toHaveBeenCalledWith("XK4T7P");
    expect(screen.getByRole("status")).toHaveTextContent(
      /Waiting for Living Room TV to finish signing in/,
    );
    expect(showSuccessMock).not.toHaveBeenCalled();

    await flushAsync(2000);
    expect(screen.getByRole("status")).toHaveTextContent(/Waiting for/);
    expect(showSuccessMock).not.toHaveBeenCalled();

    getDevicesMock.mockResolvedValue(
      devicesResponse([existing, makeDevice(2, "Living Room TV")]),
    );
    await flushAsync(2000);

    expect(screen.getByRole("status")).toHaveTextContent(
      "Living Room TV is connected",
    );
    expect(showSuccessMock).toHaveBeenCalledWith(
      "Device connected",
      "Living Room TV is now signed in.",
    );
  });

  it("softens the message when the device has not connected before the deadline", async () => {
    vi.useFakeTimers();
    const queryClient = renderCard();

    const existing = makeDevice(1, "Old Phone");
    queryClient.setQueryData([DEVICES_KEY], devicesResponse([existing]));
    getDevicesMock.mockResolvedValue(devicesResponse([existing]));

    await submitCodeAndConfirm();
    expect(screen.getByRole("status")).toHaveTextContent(/Waiting for/);

    // The device never polls; past the deadline the card stops waiting but
    // never reports an error, because the approval itself succeeded.
    await flushAsync(32_000);

    expect(screen.getByRole("status")).toHaveTextContent("Device approved");
    expect(screen.getByRole("status")).toHaveTextContent(
      /should appear under Devices shortly/,
    );
    expect(showSuccessMock).not.toHaveBeenCalled();
  });

  it("stops waiting at the deadline even while every poll fails", async () => {
    vi.useFakeTimers();
    renderCard();
    getDevicesMock.mockResolvedValue(apiFailure("devices query failed", 500));

    await submitCodeAndConfirm();
    expect(screen.getByRole("status")).toHaveTextContent(/Waiting for/);

    await flushAsync(32_000);

    expect(screen.getByRole("status")).toHaveTextContent("Device approved");
    // The failing poll stops with the wait instead of running on forever.
    const pollsAtDeadline = getDevicesMock.mock.calls.length;
    await flushAsync(10_000);
    expect(getDevicesMock.mock.calls.length).toBe(pollsAtDeadline);
  });

  it("rejects codes that are not six characters without calling the API", async () => {
    const user = userEvent.setup();
    renderCard();

    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    await user.type(input, "AB");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(lookupQuickConnectMock).not.toHaveBeenCalled();

    const error = await screen.findByRole("alert");
    expect(error).toHaveTextContent("Enter the 6-character code");
    expect(input).toHaveAttribute("aria-invalid", "true");
    // The error is added to the help, not swapped for it, and the field that
    // has to change takes focus.
    expect(input).toHaveAttribute(
      "aria-describedby",
      expect.stringContaining(error.id),
    );
    expect(input).toHaveAccessibleDescription(
      /^6 characters, never containing I, L, O, 0 or 1\./,
    );
    expect(input).toHaveFocus();
  });

  it("accepts a pasted code that carries whitespace or dashes", async () => {
    const user = userEvent.setup();
    renderCard();

    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    await user.click(input);
    await user.paste(" xk4-t7p ");
    expect(input).toHaveValue("XK4T7P");

    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(lookupQuickConnectMock).toHaveBeenCalledWith("XK4T7P");
  });

  it("keeps a trailing invalid character instead of truncating it away", async () => {
    const user = userEvent.setup();
    renderCard();

    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    await user.click(input);
    await user.paste("XK4T7P!");
    expect(input).toHaveValue("XK4T7P!");

    await user.click(screen.getByRole("button", { name: "Continue" }));

    // Dropping the stray character would submit a code the user never entered
    // and spend one of the ten approval attempts allowed per five minutes.
    expect(lookupQuickConnectMock).not.toHaveBeenCalled();
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Enter the 6-character code",
    );
  });

  it("accepts a code pasted with non-breaking spaces", async () => {
    const user = userEvent.setup();
    renderCard();

    // A code copied out of rendered markup can carry U+00A0 rather than a
    // plain space, and unlike a newline the input keeps it.
    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    await user.click(input);
    await user.paste("XK4 T7P");
    expect(input).toHaveValue("XK4T7P");

    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(lookupQuickConnectMock).toHaveBeenCalledWith("XK4T7P");
  });

  it("rejects characters the code alphabet excludes without calling the API", async () => {
    const user = userEvent.setup();
    renderCard();

    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    await user.type(input, "XK40OP");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(lookupQuickConnectMock).not.toHaveBeenCalled();

    const error = await screen.findByRole("alert");
    expect(error).toHaveTextContent("Codes never contain I, L, O, 0 or 1");
    expect(input).toHaveAttribute("aria-invalid", "true");
    // The error is added to the help, not swapped for it, and the field that
    // has to change takes focus.
    expect(input).toHaveAttribute(
      "aria-describedby",
      expect.stringContaining(error.id),
    );
    expect(input).toHaveAccessibleDescription(
      /^6 characters, never containing I, L, O, 0 or 1\./,
    );
    expect(input).toHaveFocus();
  });

  it("shows an actionable message when the looked-up code is invalid or expired", async () => {
    lookupQuickConnectMock.mockResolvedValue(
      apiFailure("404 - The resource you requested was not found.", 404),
    );

    const user = userEvent.setup();
    renderCard();

    await user.type(
      screen.getByRole("textbox", { name: "Quick Connect code" }),
      "ZZZZZZ",
    );
    await user.click(screen.getByRole("button", { name: "Continue" }));

    const error = await screen.findByRole("alert");
    expect(error).toHaveTextContent(/invalid or has expired/);
    expect(
      screen.getByRole("textbox", { name: "Quick Connect code" }),
    ).toBeInTheDocument();
  });

  it("returns to the code input when the code expires between lookup and approval", async () => {
    approveQuickConnectMock.mockResolvedValue(
      apiFailure("404 - The resource you requested was not found.", 404),
    );

    const user = userEvent.setup();
    renderCard();

    await user.type(
      screen.getByRole("textbox", { name: "Quick Connect code" }),
      "XK4T7P",
    );
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await screen.findByRole("heading", { name: "Approve this device?" });

    await user.click(screen.getByRole("button", { name: "Approve device" }));

    const error = await screen.findByRole("alert");
    expect(error).toHaveTextContent(/invalid or has expired/);
    expect(
      screen.getByRole("textbox", { name: "Quick Connect code" }),
    ).toBeInTheDocument();
    expect(showActionFailedMock).toHaveBeenCalled();
  });

  // Continue and "Approve device" disable themselves while the server
  // answers, which dropped focus on the page body in a real browser.
  it("moves focus from Continue to the code the server refused", async () => {
    let finish: (value: unknown) => void = () => {};
    lookupQuickConnectMock.mockReturnValue(
      new Promise(resolve => {
        finish = resolve;
      }),
    );
    const user = userEvent.setup();
    renderCard();

    const code = screen.getByRole("textbox", { name: "Quick Connect code" });
    await user.type(code, "ZZZZZZ");
    screen.getByRole("button", { name: "Continue" }).focus();
    await user.keyboard("{Enter}");

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Checking..." })).toBeDisabled(),
    );
    expect(code).toHaveFocus();

    finish(apiFailure("404 - The resource you requested was not found.", 404));
    await screen.findByRole("alert");
    expect(code).toHaveFocus();
  });

  it("holds focus on the step heading while approving, and returns it to Approve when refused", async () => {
    let finish: (value: unknown) => void = () => {};
    approveQuickConnectMock.mockReturnValue(
      new Promise(resolve => {
        finish = resolve;
      }),
    );
    const user = userEvent.setup();
    renderCard();

    await user.type(
      screen.getByRole("textbox", { name: "Quick Connect code" }),
      "XK4T7P{Enter}",
    );
    const heading = await screen.findByRole("heading", {
      name: "Approve this device?",
    });
    screen.getByRole("button", { name: "Approve device" }).focus();
    await user.keyboard("{Enter}");

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Approving..." })).toBeDisabled(),
    );
    expect(heading).toHaveFocus();

    finish(apiFailure("internal_error", 500));
    const approve = await screen.findByRole("button", { name: "Approve device" });
    await waitFor(() => expect(approve).toHaveFocus());
    expect(screen.getByRole("alert")).toBeInTheDocument();
  });

  // Continue hands focus to the code field while the lookup runs, so a typed
  // key lands in it.
  it("approves the code whose device it shows, not one typed during the lookup", async () => {
    const user = userEvent.setup();
    let answer: (value: unknown) => void = () => {};
    lookupQuickConnectMock.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    renderCard();

    const input = screen.getByRole("textbox", { name: "Quick Connect code" });
    await user.type(input, "XK4T7P");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(input).toHaveFocus();
    await user.keyboard("{Backspace}2");
    expect(input).toHaveValue("XK4T7P");
    await act(async () => answer(apiSuccess(PENDING_DEVICE)));

    expect(await screen.findByText("Living Room TV")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Approve device" }));

    await waitFor(() => expect(approveQuickConnectMock).toHaveBeenCalledOnce());
    expect(approveQuickConnectMock).toHaveBeenCalledWith("XK4T7P");
  });

  it("keeps the device on screen until its approval is answered", async () => {
    const user = userEvent.setup();
    let answer: (value: unknown) => void = () => {};
    approveQuickConnectMock.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    renderCard();

    await user.type(screen.getByRole("textbox", { name: "Quick Connect code" }), "XK4T7P");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await user.click(await screen.findByRole("button", { name: "Approve device" }));
    await waitFor(() => expect(approveQuickConnectMock).toHaveBeenCalledOnce());
    const back = screen.getByRole("button", { name: "Back" });
    expect(back).toBeDisabled();
    await user.click(back);
    await act(async () => answer({ error: false }));

    expect(
      await screen.findByRole("heading", { name: /^Waiting for Living Room TV/ }),
    ).toBeInTheDocument();
  });

  it("does not wait for the connection with Back disabled", async () => {
    const user = userEvent.setup();
    renderCard();

    goOffline();
    await user.type(screen.getByRole("textbox", { name: "Quick Connect code" }), "XK4T7P");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    approveQuickConnectMock.mockResolvedValue(apiFailure("offline", 500));
    await user.click(await screen.findByRole("button", { name: "Approve device" }));

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Back" })).toBeEnabled();
  });

  // DevicesCard refetches the same list on a return to the window; offline that
  // request waits for the connection, and the approval must not wait with it.
  it("does not wait behind a devices request the connection holds, nor lose the list", async () => {
    const user = userEvent.setup();
    const queryClient = renderCard();
    const { queryKey } = devicesQueryOpts();
    const listed = devicesResponse([makeDevice(1, "Bedroom TV")]);
    queryClient.setQueryData(queryKey, listed);
    await user.type(screen.getByRole("textbox", { name: "Quick Connect code" }), "XK4T7P");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    const approve = await screen.findByRole("button", { name: "Approve device" });

    goOffline();
    void queryClient.query({ ...devicesQueryOpts(), staleTime: 0 }).catch(() => {});
    expect(queryClient.getQueryState(queryKey)?.fetchStatus).toBe("paused");
    getDevicesMock.mockResolvedValue(apiFailure("offline", 500));
    approveQuickConnectMock.mockResolvedValue(apiFailure("offline", 500));
    await user.click(approve);

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Back" })).toBeEnabled();
    expect(queryClient.getQueryData(queryKey)).toEqual(listed);
  });

  it("leaves a device list that changed during the approval alone", async () => {
    const user = userEvent.setup();
    const queryClient = renderCard();
    const { queryKey } = devicesQueryOpts();
    let answerBaseline: (value: unknown) => void = () => {};
    getDevicesMock.mockReturnValue(new Promise(resolve => { answerBaseline = resolve; }));
    approveQuickConnectMock.mockResolvedValue(apiFailure("code expired", 404));

    await user.type(screen.getByRole("textbox", { name: "Quick Connect code" }), "XK4T7P");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await user.click(await screen.findByRole("button", { name: "Approve device" }));
    await waitFor(() => expect(getDevicesMock).toHaveBeenCalledOnce());
    // The phone is revoked while the older list is still on its way.
    const revoked = devicesResponse([]);
    queryClient.setQueryData(queryKey, revoked);
    await act(async () => answerBaseline(devicesResponse([makeDevice(1, "Old Phone")])));

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(queryClient.getQueryData(queryKey)).toEqual(revoked);
  });

  it("takes the devices it knows from after the approval, not from an old list", async () => {
    vi.useFakeTimers();
    const queryClient = renderCard();
    queryClient.setQueryData([DEVICES_KEY], devicesResponse([]));
    await flushAsync(1000);
    // Same name as the one being paired, but signed in before the approval.
    const earlier = devicesResponse([makeDevice(1, "Living Room TV")]);
    getDevicesMock.mockResolvedValueOnce(apiFailure("devices query failed", 500));
    getDevicesMock.mockResolvedValue(earlier);

    await submitCodeAndConfirm();
    await flushAsync(4000);

    expect(screen.getByRole("status")).toHaveTextContent(/Waiting for/);
    expect(showSuccessMock).not.toHaveBeenCalled();
  });
});
