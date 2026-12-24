import { onlineManager } from "@tanstack/react-query";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import NotificationBell from "@/components/app/NotificationBell";
import { FOCUS_VISIBLE_RING_CLASS } from "@/lib/constants";
import { authUserQueryOpts } from "@/lib/query-opts";
import type { ApiResponseType } from "@/types/api";
import type {
  NotificationListItemType,
  NotificationsListResponseType,
  UnreadNotificationCountResponseType,
} from "@/types/notifications";
import { apiFailure, apiSuccess } from "../helpers/api";
import { authUser } from "../helpers/fixtures";
import { goOffline } from "../helpers/offline";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";

const apiMocks = vi.hoisted(() => ({
  getNotifications: vi.fn(),
  getUnreadNotificationCount: vi.fn(),
  markNotificationRead: vi.fn(),
  markAllNotificationsRead: vi.fn(),
  deleteNotification: vi.fn(),
}));
const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
}));

vi.mock("@/lib/api", async importOriginal => {
  const { mockApiRequest } = await import("../helpers/api");
  return {
    ...(await mockApiRequest(importOriginal, {
      "/api/notifications": () => apiMocks.getNotifications(),
      "/api/notifications/unread-count": () => apiMocks.getUnreadNotificationCount(),
    })),
    markNotificationRead: apiMocks.markNotificationRead,
    markAllNotificationsRead: apiMocks.markAllNotificationsRead,
    deleteNotification: apiMocks.deleteNotification,
  };
});

vi.mock("@/lib/toast-helpers", () => toastMocks);

// Radix Popover relies on pointer capture APIs that jsdom does not implement.
beforeAll(() => {
  Element.prototype.hasPointerCapture = vi.fn();
  Element.prototype.setPointerCapture = vi.fn();
  Element.prototype.releasePointerCapture = vi.fn();
  Element.prototype.scrollIntoView = vi.fn();
});

function notification(
  overrides: Partial<NotificationListItemType> = {},
): NotificationListItemType {
  return {
    id: 1,
    title: "movie_request",
    message: "Requester wants Dune",
    is_read: false,
    created_by_name: "Music Fan",
    created_at: "2026-01-01 00:00:00",
    ...overrides,
  };
}

function listResponse(
  notifications: NotificationListItemType[],
): ApiResponseType<NotificationsListResponseType> {
  return apiSuccess({
    notifications,
    unread_count: notifications.filter(item => !item.is_read).length,
  });
}

function countResponse(
  unread: number,
): ApiResponseType<UnreadNotificationCountResponseType> {
  return apiSuccess({ unread_count: unread });
}

// The shell's guard has already cached the signed-in user; requests reach
// administrators only, so the bell polls for them alone.
function renderBell({ isAdmin = true }: { isAdmin?: boolean } = {}) {
  const queryClient = createTestQueryClient();
  queryClient.setQueryData(
    authUserQueryOpts().queryKey,
    authUser({ is_admin: isAdmin }),
  );

  renderWithQueryClient(<NotificationBell />, { queryClient });
  return queryClient;
}

beforeEach(() => {
  apiMocks.getNotifications.mockResolvedValue(listResponse([notification()]));
  apiMocks.getUnreadNotificationCount.mockResolvedValue(countResponse(1));
  apiMocks.markNotificationRead.mockResolvedValue(apiSuccess({}));
  apiMocks.markAllNotificationsRead.mockResolvedValue(apiSuccess({}));
  apiMocks.deleteNotification.mockResolvedValue(apiSuccess({}));
});

describe("NotificationBell", () => {
  it("shows the unread count in the badge and the accessible label", async () => {
    apiMocks.getUnreadNotificationCount.mockResolvedValue(countResponse(3));

    renderBell();

    const trigger = await screen.findByRole("button", {
      name: "Notifications, 3 unread",
    });
    expect(trigger).toBeInTheDocument();
    expect(screen.getByText("3")).toBeInTheDocument();
  });

  it("does not poll the unread count for a reader who is not an administrator", async () => {
    const user = userEvent.setup();
    apiMocks.getNotifications.mockResolvedValue(listResponse([]));
    renderBell({ isAdmin: false });

    await user.click(screen.getByRole("button", { name: "Notifications" }));
    expect(await screen.findByText("You're all caught up.")).toBeVisible();
    expect(apiMocks.getUnreadNotificationCount).not.toHaveBeenCalled();
  });

  it("drops the badge once the reader is confirmed to no longer be an administrator", async () => {
    apiMocks.getUnreadNotificationCount.mockResolvedValue(countResponse(3));
    const queryClient = renderBell();
    await screen.findByRole("button", { name: "Notifications, 3 unread" });

    act(() => {
      queryClient.setQueryData(
        authUserQueryOpts().queryKey,
        authUser({ is_admin: false }),
      );
    });

    expect(
      await screen.findByRole("button", { name: "Notifications" }),
    ).toBeInTheDocument();
    expect(screen.queryByText("3")).not.toBeInTheDocument();
  });

  it("keeps the badge while the session check fails", async () => {
    apiMocks.getUnreadNotificationCount.mockResolvedValue(countResponse(3));
    const queryClient = renderBell();
    await screen.findByRole("button", { name: "Notifications, 3 unread" });

    // Query observers notify on a later tick: let the bell re-render before
    // asserting that nothing changed.
    await act(async () => {
      queryClient.setQueryData(
        authUserQueryOpts().queryKey,
        apiFailure("500 - internal error"),
      );
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    expect(
      screen.getByRole("button", { name: "Notifications, 3 unread" }),
    ).toBeInTheDocument();
  });

  it("opens the panel, lists notifications, and marks an unread one read on click", async () => {
    const user = userEvent.setup();
    renderBell();

    await user.click(
      await screen.findByRole("button", { name: "Notifications, 1 unread" }),
    );

    expect(await screen.findByText("Requester wants Dune")).toBeVisible();
    expect(screen.getByText("Movie request")).toBeVisible();

    await user.click(screen.getByText("Requester wants Dune"));

    await waitFor(() => {
      expect(apiMocks.markNotificationRead).toHaveBeenCalledWith(1);
    });
  });

  // Both controls of a row once showed the browser's own outline instead of
  // the app's ring.
  it("rings a row and its dismiss button the way every control is ringed", async () => {
    const user = userEvent.setup();
    renderBell();

    await user.click(
      await screen.findByRole("button", { name: "Notifications, 1 unread" }),
    );

    const row = await screen.findByRole("button", {
      name: /^Unread notification, Movie request/,
    });
    expect(row).toHaveClass(...FOCUS_VISIBLE_RING_CLASS.split(" "));

    const dismiss = screen.getByRole("button", {
      name: /^Dismiss unread notification, Movie request/,
    });
    expect(dismiss).toHaveAttribute("data-slot", "button");
    expect(dismiss).toHaveAttribute("data-variant", "ghost-muted");
    expect(dismiss).toHaveAttribute("data-size", "icon-sm");
  });

  it("exposes read state and notification context to assistive tech", async () => {
    apiMocks.getNotifications.mockResolvedValue(
      listResponse([
        notification(),
        notification({
          id: 2,
          title: "album_request",
          message: "Requester wants Random Access Memories",
          is_read: true,
          created_by_name: "Album Fan",
        }),
      ]),
    );

    const user = userEvent.setup();
    renderBell();

    await user.click(
      await screen.findByRole("button", { name: "Notifications, 1 unread" }),
    );

    expect(
      await screen.findByRole("button", {
        name: /^Unread notification, Movie request, from Music Fan, Requester wants Dune/,
      }),
    ).toBeVisible();
    expect(
      screen.getByRole("button", {
        name: /^Read notification, Album request, from Album Fan, Requester wants Random Access Memories/,
      }),
    ).toBeVisible();
    expect(
      screen.getByRole("button", {
        name: "Dismiss unread notification, Movie request, from Music Fan, Requester wants Dune",
      }),
    ).toBeVisible();
    expect(
      screen.getByRole("button", {
        name: "Dismiss read notification, Album request, from Album Fan, Requester wants Random Access Memories",
      }),
    ).toBeVisible();
  });

  it("syncs stale unread count state from the fetched notification list", async () => {
    apiMocks.getUnreadNotificationCount.mockResolvedValue(countResponse(0));
    apiMocks.getNotifications.mockResolvedValue(listResponse([notification()]));

    const user = userEvent.setup();
    renderBell();

    await user.click(
      await screen.findByRole("button", { name: "Notifications" }),
    );

    expect(await screen.findByText("Requester wants Dune")).toBeVisible();
    expect(
      await screen.findByRole("button", { name: "Notifications, 1 unread" }),
    ).toBeInTheDocument();

    await user.click(
      await screen.findByRole("button", { name: "Mark all read" }),
    );

    await waitFor(() => {
      expect(apiMocks.markAllNotificationsRead).toHaveBeenCalledTimes(1);
    });
  });

  it("marks all notifications read", async () => {
    const user = userEvent.setup();
    renderBell();

    await user.click(
      await screen.findByRole("button", { name: "Notifications, 1 unread" }),
    );

    await user.click(
      await screen.findByRole("button", { name: "Mark all read" }),
    );

    await waitFor(() => {
      expect(apiMocks.markAllNotificationsRead).toHaveBeenCalledTimes(1);
    });
  });

  it("dismisses a notification", async () => {
    const user = userEvent.setup();
    renderBell();

    await user.click(
      await screen.findByRole("button", { name: "Notifications, 1 unread" }),
    );

    await user.click(
      await screen.findByRole("button", {
        name: "Dismiss unread notification, Movie request, from Music Fan, Requester wants Dune",
      }),
    );

    await waitFor(() => {
      expect(apiMocks.deleteNotification).toHaveBeenCalledWith(1);
    });
  });

  it("shows the empty state when there are no notifications", async () => {
    apiMocks.getUnreadNotificationCount.mockResolvedValue(countResponse(0));
    apiMocks.getNotifications.mockResolvedValue(listResponse([]));

    const user = userEvent.setup();
    renderBell();

    const trigger = await screen.findByRole("button", { name: "Notifications" });
    await user.click(trigger);

    expect(await screen.findByText("You're all caught up.")).toBeVisible();
  });

  it("keeps loading while the list waits for the connection", async () => {
    goOffline();
    const user = userEvent.setup();
    renderBell();

    await user.click(screen.getByRole("button", { name: "Notifications" }));
    expect(screen.getByLabelText("Loading notifications")).toBeInTheDocument();

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByText("Requester wants Dune")).toBeInTheDocument();
    expect(screen.queryByLabelText("Loading notifications")).toBeNull();
  });

  it("shows an alert for notification error envelopes without showing the empty state", async () => {
    apiMocks.getUnreadNotificationCount.mockResolvedValue(countResponse(0));
    apiMocks.getNotifications.mockResolvedValue(apiFailure("Unable to complete request"));

    const user = userEvent.setup();
    renderBell();

    await user.click(
      await screen.findByRole("button", { name: "Notifications" }),
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Unable to refresh notifications.",
    );
    expect(screen.queryByText("You're all caught up.")).not.toBeInTheDocument();
  });

  it("does not show the empty state when notification refresh rejects", async () => {
    apiMocks.getUnreadNotificationCount.mockResolvedValue(countResponse(0));
    apiMocks.getNotifications.mockRejectedValue(new Error("network down"));

    const user = userEvent.setup();
    renderBell();

    await user.click(
      await screen.findByRole("button", { name: "Notifications" }),
    );

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Unable to refresh notifications.",
    );
    expect(screen.queryByText("You're all caught up.")).not.toBeInTheDocument();
  });

  it("preserves the previous successful list after a later refresh failure", async () => {
    apiMocks.getNotifications
      .mockResolvedValueOnce(listResponse([notification()]))
      .mockResolvedValueOnce(apiFailure("Unable to complete request"));

    const user = userEvent.setup();
    renderBell();

    const trigger = await screen.findByRole("button", {
      name: "Notifications, 1 unread",
    });
    await user.click(trigger);

    expect(await screen.findByText("Requester wants Dune")).toBeVisible();

    await user.click(trigger);
    await user.click(trigger);

    await waitFor(() => {
      expect(apiMocks.getNotifications).toHaveBeenCalledTimes(2);
    });
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Unable to refresh notifications.",
    );
    expect(screen.getByText("Requester wants Dune")).toBeVisible();
    expect(screen.queryByText("You're all caught up.")).not.toBeInTheDocument();
  });
});
