import type React from "react";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { USER_NAME_MAX_LENGTH } from "@/lib/constants";
import { authUserFrom, authUserQueryOpts } from "@/lib/query-opts";
import { forgetEndedSession, isSessionEnding } from "@/lib/session";
import type { AuthUser } from "@/types/user";
import {
  apiFailure,
  apiSuccess,
  deferredResponse,
  jsonResponse,
  requestURL,
  stubApi,
} from "../helpers/api";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";
import { authUserData } from "../helpers/fixtures";
import { passwordCases } from "../helpers/password-cases";
import { renderRoute } from "../helpers/render-route";
import { scanStatuses } from "../helpers/scan-status";
import { mutationSettled } from "../helpers/session";

const showValidationErrorMock = vi.fn();
const showActionFailedMock = vi.fn();
const showSuccessMock = vi.fn();
const showErrorMock = vi.fn();
const showInfoMock = vi.fn();

vi.mock("@/components/app/AppShell", () => ({
  default: ({ children }: { children: React.ReactNode }) => (
    <main id="main">{children}</main>
  ),
}));

vi.mock("@/lib/toast-helpers", () => ({
  showValidationError: (...args: unknown[]) =>
    showValidationErrorMock(...args),
  showActionFailed: (...args: unknown[]) => showActionFailedMock(...args),
  showSuccess: (...args: unknown[]) => showSuccessMock(...args),
  showError: (...args: unknown[]) => showErrorMock(...args),
  showInfo: (...args: unknown[]) => showInfoMock(...args),
}));

type CapturedRequest = {
  method: string;
  url: string;
  body: unknown;
};

function testUser(overrides: Partial<AuthUser> = {}): AuthUser {
  return authUserData({
    id: 2,
    name: "Dana Scully",
    email: "dana@example.com",
    ...overrides,
  });
}

function isNameBody(body: unknown): body is { name: string } {
  return (
    typeof body === "object" &&
    body !== null &&
    "name" in body &&
    typeof body.name === "string"
  );
}

type AccountFetchOptions = {
  /** Answers the avatar URL request in place of the stored-copy reply. */
  avatarResponse?: Promise<Response>;
  /** Saves a name change; by default the server refuses it as taken. */
  acceptName?: boolean;
  /** Answers a password change as the server does a wrong current password. */
  rejectPassword?: boolean;
  /** Answers a password change as the server does a new password it refuses. */
  rejectNewPassword?: boolean;
  /** Answers a password change with a server error about neither field. */
  failPassword?: boolean;
  /** Answers a password change in place of the reply the flags pick. */
  passwordResponse?: Promise<Response>;
  /** Answers the avatar upload in place of the stored-copy reply. */
  uploadResponse?: Promise<Response>;
  /** Answers an email change; by default the server saves it. */
  emailResponse?: Promise<Response>;
  /** Answers the account deletion; by default the server deletes it. */
  deleteResponse?: Promise<Response>;
};

function setupAccountFetch(
  user: AuthUser = testUser(),
  {
    avatarResponse,
    acceptName = false,
    rejectPassword = false,
    rejectNewPassword = false,
    failPassword = false,
    passwordResponse,
    uploadResponse,
    emailResponse,
    deleteResponse,
  }: AccountFetchOptions = {},
) {
  let currentUser: AuthUser | null = user;

  return stubApi(
    {
      "/api/auth/user": () =>
        currentUser
          ? { user: currentUser }
          : jsonResponse(apiFailure("not authenticated"), 401),
      "GET /api/devices": { devices: [] },
      // The shell polls scan progress for administrators.
      "GET /api/settings/scan": scanStatuses(),
      "PUT /api/user/password": () => {
        if (passwordResponse) return passwordResponse;
        if (failPassword) {
          return jsonResponse(apiFailure("internal server error"), 500);
        }
        if (rejectNewPassword) {
          return jsonResponse(apiFailure("new password must be at least 9 characters"), 400);
        }
        if (rejectPassword) {
          return jsonResponse(apiFailure("current password is incorrect"), 401);
        }
        return jsonResponse({
          error: false,
          message: "Password updated successfully",
        });
      },
      "PUT /api/user/email": () => emailResponse ?? { user: currentUser },
      "PUT /api/user/name": ({ init }) => {
        const body =
          typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
        if (acceptName && currentUser && isNameBody(body)) {
          currentUser = { ...currentUser, name: body.name };
          return { user: currentUser };
        }
        return jsonResponse(apiFailure("name is already taken"), 409);
      },
      "PUT /api/user/avatar": () => {
        if (avatarResponse) return avatarResponse;
        // The server stores its own copy of the image and answers with it.
        currentUser = currentUser && {
          ...currentUser,
          avatar: "/api/static/avatars/2-stored.webp",
        };
        return { user: currentUser };
      },
      "POST /api/user/avatar/upload": () =>
        uploadResponse ?? { user: currentUser },
      "DELETE /api/user": () => {
        if (deleteResponse) return deleteResponse;
        currentUser = null;
        return jsonResponse({
          error: false,
          message: "Account deleted successfully",
        });
      },
    },
    { user: null },
  );
}

type FetchMock = ReturnType<typeof stubApi>;

async function renderAccountRoute(
  user = testUser(),
  options: AccountFetchOptions = {},
) {
  const fetchMock = setupAccountFetch(user, options);
  const { router, queryClient } = await renderRoute("/settings/account");

  await screen.findByText("Profile information");
  return { fetchMock, router, queryClient };
}

/** Every request the page sent, in order. */
function capturedRequests(fetchMock: FetchMock): CapturedRequest[] {
  return fetchMock.mock.calls.map(([input, init]) => ({
    method: init?.method ?? "GET",
    url: requestURL(input),
    body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
  }));
}

function requestsFor(fetchMock: FetchMock, method: string, url: string) {
  return capturedRequests(fetchMock).filter(
    request => request.method === method && request.url === url,
  );
}

async function fillPasswordForm(
  user: ReturnType<typeof userEvent.setup>,
  current: string,
  next: string,
) {
  await user.type(screen.getByLabelText("Current password"), current);
  await user.type(screen.getByLabelText("New password"), next);
  await user.type(screen.getByLabelText("Confirm new password"), next);
}

// Deleting the account ends the session; a test that stops before the login
// page forgets it would leave it ending for the next one.
afterEach(() => {
  if (isSessionEnding()) forgetEndedSession();
});

describe("Account settings", () => {
  it("keeps the signed-in user when the server refuses a name change", async () => {
    const user = userEvent.setup();
    const { fetchMock } = await renderAccountRoute();
    const userRequestsBefore = requestsFor(fetchMock, "GET", "/api/auth/user").length;

    const nameInput = screen.getByLabelText("Name");
    await user.clear(nameInput);
    await user.type(nameInput, "Fox Mulder");
    await user.click(screen.getByRole("button", { name: "Save profile" }));

    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "update name",
        expect.objectContaining({ status: 409 }),
      );
    });
    // A refusal changes nothing on the server, so nothing is refetched over
    // the cached user (a network error there used to replace it).
    expect(requestsFor(fetchMock, "GET", "/api/auth/user")).toHaveLength(
      userRequestsBefore,
    );
    expect(screen.getByText("Profile information")).toBeInTheDocument();
  });

  it("caches the avatar the server stored rather than the URL typed in", async () => {
    const user = userEvent.setup();
    const { queryClient } = await renderAccountRoute();

    await user.type(
      screen.getByLabelText("Image URL"),
      "https://example.com/me.jpg",
    );
    await user.click(screen.getByRole("button", { name: "Set URL" }));

    await waitFor(() => {
      expect(showSuccessMock).toHaveBeenCalledWith("Avatar updated successfully");
    });
    expect(
      authUserFrom(queryClient.getQueryData(authUserQueryOpts().queryKey))
        ?.avatar,
    ).toBe("/api/static/avatars/2-stored.webp");
  });

  it("drops an avatar response that arrives after the session ended", async () => {
    const user = userEvent.setup();
    const avatarRequest = deferredResponse();
    const { router, queryClient } = await renderAccountRoute(testUser(), {
      avatarResponse: avatarRequest.promise,
    });

    await user.type(
      screen.getByLabelText("Image URL"),
      "https://example.com/me.jpg",
    );
    await user.click(screen.getByRole("button", { name: "Set URL" }));
    await screen.findByRole("button", { name: "Saving..." });

    // What useEndSession does on logout; the login page then clears the cache.
    await router.navigate({
      to: "/login",
      replace: true,
      state: previous => ({ ...previous, loggedOut: true }),
    });
    await waitFor(() => {
      expect(queryClient.getQueryCache().getAll()).toEqual([]);
    });

    // Wait for the mutation itself to finish, callbacks included, rather than
    // for a fixed time a slow callback could outlast.
    const settled = mutationSettled(queryClient);
    avatarRequest.resolve(
      jsonResponse(apiSuccess({ user: testUser({ avatar: "/api/static/avatars/2-stored.webp" }) })),
    );
    await settled;

    expect(queryClient.getQueryCache().getAll()).toEqual([]);
    expect(showSuccessMock).not.toHaveBeenCalled();
    expect(showActionFailedMock).not.toHaveBeenCalled();
  });

  // Saving both fields sends the email first and the name once it answers.
  // An email answer that lands in the next session must not start the name
  // change there, where it would go out with the next reader's cookie.
  it("does not send the name change once the session ended during the email save", async () => {
    const user = userEvent.setup();
    const emailRequest = deferredResponse();
    const { router, fetchMock, queryClient } = await renderAccountRoute(testUser(), {
      emailResponse: emailRequest.promise,
      acceptName: true,
    });

    const emailInput = screen.getByLabelText("Email");
    await user.clear(emailInput);
    await user.type(emailInput, "fox@example.com");
    const nameInput = screen.getByLabelText("Name");
    await user.clear(nameInput);
    await user.type(nameInput, "Fox Mulder");
    await user.click(screen.getByRole("button", { name: "Save profile" }));
    await waitFor(() => {
      expect(requestsFor(fetchMock, "PUT", "/api/user/email")).toHaveLength(1);
    });

    await router.navigate({
      to: "/login",
      replace: true,
      state: previous => ({ ...previous, loggedOut: true }),
    });

    await waitFor(() => {
      expect(queryClient.getQueryCache().getAll()).toEqual([]);
    });

    // The email mutation finishing (callbacks included), then the save
    // handler's continuation after mutateAsync, which act flushes.
    const settled = mutationSettled(queryClient);
    emailRequest.resolve(
      jsonResponse(apiSuccess({ user: testUser({ email: "fox@example.com" }) })),
    );
    await settled;
    await act(async () => {});

    expect(requestsFor(fetchMock, "PUT", "/api/user/name")).toHaveLength(0);
    expect(showSuccessMock).not.toHaveBeenCalled();
  });

  it("undoes only the avatar when the URL fails after a name change saved", async () => {
    const user = userEvent.setup();
    const avatarRequest = deferredResponse();
    const { queryClient } = await renderAccountRoute(testUser(), {
      avatarResponse: avatarRequest.promise,
      acceptName: true,
    });
    const cachedUser = () =>
      authUserFrom(queryClient.getQueryData(authUserQueryOpts().queryKey));

    await user.type(
      screen.getByLabelText("Image URL"),
      "https://example.com/me.jpg",
    );
    await user.click(screen.getByRole("button", { name: "Set URL" }));
    await waitFor(() => {
      expect(cachedUser()?.avatar).toBe("https://example.com/me.jpg");
    });

    const nameInput = screen.getByLabelText("Name");
    await user.clear(nameInput);
    await user.type(nameInput, "Fox Mulder");
    await user.click(screen.getByRole("button", { name: "Save profile" }));
    await waitFor(() => {
      expect(showSuccessMock).toHaveBeenCalledWith("Name updated successfully");
    });

    avatarRequest.resolve(
      jsonResponse(apiFailure("avatar unreachable"), 422),
    );
    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "update avatar",
        expect.objectContaining({ status: 422 }),
      );
    });

    expect(cachedUser()).toMatchObject({ name: "Fox Mulder", avatar: null });
  });

  it.each(passwordCases)("validates $name when changing a password", async ({ password, error }) => {
    const user = userEvent.setup();
    const { fetchMock } = await renderAccountRoute();
    const input = screen.getByLabelText("New password");
    expect(input).not.toHaveAttribute("maxlength");
    expect(input).toHaveAccessibleDescription("At least 9 characters.");
    fireEvent.change(screen.getByLabelText("Current password"), { target: { value: "CurrentPass123" } });
    fireEvent.change(input, { target: { value: password } });
    fireEvent.change(screen.getByLabelText("Confirm new password"), { target: { value: password } });
    await user.click(screen.getByRole("button", { name: "Update password" }));

    if (error) {
      const alert = screen.getByRole("alert");
      expect(alert).toHaveTextContent(`New password ${error}`);
      expect(input).toHaveAttribute("aria-invalid", "true");
      expect(input).toHaveAccessibleDescription(expect.stringContaining(`New password ${error}`));
      expect(input).toHaveFocus();
      expect(input).toHaveValue(password);
      expect(requestsFor(fetchMock, "PUT", "/api/user/password")).toHaveLength(0);
    } else {
      await waitFor(() => expect(requestsFor(fetchMock, "PUT", "/api/user/password")).toHaveLength(1));
      expect(requestsFor(fetchMock, "PUT", "/api/user/password")[0].body).toEqual({
        current_password: "CurrentPass123",
        new_password: password,
      });
    }
  });

  // The server answers a wrong current password with a 401, which here is
  // about the password, not the session.
  it("keeps a wrong current password on the form instead of signing out", async () => {
    const user = userEvent.setup();
    const { router } = await renderAccountRoute(testUser(), { rejectPassword: true });

    await fillPasswordForm(user, "WrongPass123", "NewPass12345");
    await user.click(screen.getByRole("button", { name: "Update password" }));

    await waitFor(() => {
      expect(screen.getByLabelText("Current password")).toHaveAttribute(
        "aria-invalid",
        "true",
      );
    });
    expect(screen.getByRole("alert")).toHaveTextContent("current password is incorrect");
    expect(router.state.location.pathname).toBe("/settings/account");
    expect(showInfoMock).not.toHaveBeenCalled();
  });

  // A refusal belongs on the field it is about, not always on Current password.
  it("puts a refusal of the new password on the new password field", async () => {
    const user = userEvent.setup();
    await renderAccountRoute(testUser(), { rejectNewPassword: true });

    await fillPasswordForm(user, "RightPass123", "NewPass12345");
    await user.click(screen.getByRole("button", { name: "Update password" }));

    const newPassword = screen.getByLabelText("New password");
    await waitFor(() =>
      expect(newPassword).toHaveAttribute("aria-invalid", "true"),
    );
    expect(newPassword).toHaveAccessibleDescription(
      /new password must be at least 9 characters/,
    );
    expect(newPassword).toHaveFocus();
    expect(screen.getByLabelText("Current password")).not.toHaveAttribute(
      "aria-invalid",
    );
  });

  // A refusal that arrives after the reader moved on used to pull focus
  // back to the password field.
  it("leaves focus where the reader moved while a password change ran", async () => {
    const user = userEvent.setup();
    const passwordRequest = deferredResponse();
    await renderAccountRoute(testUser(), {
      passwordResponse: passwordRequest.promise,
    });

    await fillPasswordForm(user, "WrongPass123", "NewPass12345");
    await user.click(screen.getByRole("button", { name: "Update password" }));
    await screen.findByRole("button", { name: /updating/i });

    const name = screen.getByRole("textbox", { name: "Name" });
    name.focus();
    passwordRequest.resolve(
      jsonResponse(apiFailure("current password is incorrect"), 401),
    );

    const current = screen.getByLabelText("Current password");
    await waitFor(() =>
      expect(current).toHaveAttribute("aria-invalid", "true"),
    );
    expect(name).toHaveFocus();
  });

  // The button disables itself while it saves and once the profile is
  // clean, which used to drop focus on the page body.
  it("keeps focus in the profile form after Save profile", async () => {
    const user = userEvent.setup();
    await renderAccountRoute(testUser(), { acceptName: true });

    const name = screen.getByRole("textbox", { name: "Name" });
    await user.clear(name);
    await user.type(name, "Riley Renamed");
    const save = screen.getByRole("button", { name: "Save profile" });
    save.focus();
    await user.keyboard("{Enter}");

    await waitFor(() => expect(save).toBeDisabled());
    expect(name).toHaveFocus();
    await waitFor(() => expect(name).toHaveValue("Riley Renamed"));
    expect(name).toHaveFocus();
  });

  // No `maxlength`: the browser counts UTF-16 units and the limit is in
  // characters, so it would cut a valid name that holds an emoji short.
  it("marks the name as required and leaves its length to validation", async () => {
    await renderAccountRoute();

    const name = screen.getByRole("textbox", { name: "Name" });
    expect(name).toBeRequired();
    expect(name).not.toHaveAttribute("maxlength");
  });

  // A failure that is not a refusal of either password used to be shown
  // as a wrong current password.
  it("leaves both password fields valid when the server fails", async () => {
    const user = userEvent.setup();
    await renderAccountRoute(testUser(), { failPassword: true });

    await fillPasswordForm(user, "RightPass123", "NewPass12345");
    await user.click(screen.getByRole("button", { name: "Update password" }));

    await waitFor(() =>
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "update password",
        expect.objectContaining({ status: 500 }),
      ),
    );
    expect(screen.getByLabelText("Current password")).not.toHaveAttribute(
      "aria-invalid",
    );
    expect(screen.getByLabelText("New password")).not.toHaveAttribute(
      "aria-invalid",
    );
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  // Both buttons disable themselves while they save, which dropped focus
  // on the page body in a real browser.
  it("keeps focus in the password form after Update password", async () => {
    const user = userEvent.setup();
    await renderAccountRoute();

    const current = screen.getByLabelText("Current password");
    await user.type(current, "RightPass123");
    await user.type(screen.getByLabelText("New password"), "NewPass12345");
    await user.type(screen.getByLabelText("Confirm new password"), "NewPass12345");
    screen.getByRole("button", { name: "Update password" }).focus();
    await user.keyboard("{Enter}");

    await waitFor(() =>
      expect(showSuccessMock).toHaveBeenCalledWith(
        "Password updated successfully",
      ),
    );
    expect(current).toHaveFocus();
  });

  it("keeps focus on the image URL after Set URL", async () => {
    const user = userEvent.setup();
    await renderAccountRoute();

    const url = screen.getByLabelText("Image URL");
    await user.type(url, "https://example.com/me.jpg");
    screen.getByRole("button", { name: "Set URL" }).focus();
    await user.keyboard("{Enter}");

    await waitFor(() =>
      expect(showSuccessMock).toHaveBeenCalledWith("Avatar updated successfully"),
    );
    expect(url).toHaveFocus();
  });

  // The dialog was not a form, so Enter in its one field did nothing.
  it("confirms account deletion with Enter once DELETE is typed", async () => {
    const user = userEvent.setup();
    const { fetchMock } = await renderAccountRoute();

    await user.click(screen.getByRole("button", { name: "Delete account" }));
    const dialog = screen.getByRole("dialog", { name: "Delete account" });
    const confirmation = within(dialog).getByLabelText("Type DELETE to confirm");

    await user.type(confirmation, "delete{Enter}");
    expect(requestsFor(fetchMock, "DELETE", "/api/user")).toHaveLength(0);

    await user.clear(confirmation);
    await user.type(confirmation, "DELETE{Enter}");
    await waitFor(() =>
      expect(requestsFor(fetchMock, "DELETE", "/api/user")).toHaveLength(1),
    );
  });

  it("keeps the hidden username autocomplete helper labeled for password managers", async () => {
    await renderAccountRoute();

    const usernameHelper = document.querySelector(
      'input[name="username"][autocomplete="username"]',
    );

    expect(usernameHelper).toBeInstanceOf(HTMLInputElement);
    expect(usernameHelper).toHaveAttribute("type", "email");
    expect(usernameHelper).toHaveAttribute("aria-label", "Account email");
    expect(usernameHelper).toHaveAttribute("hidden");
    expect(usernameHelper).toHaveAttribute("readonly");
    expect(usernameHelper).toHaveValue("dana@example.com");
  });

  it("exposes short password validation to assistive technology", async () => {
    const user = userEvent.setup();
    const { fetchMock } = await renderAccountRoute();

    await fillPasswordForm(user, "CurrentPass123", "short");
    await user.click(screen.getByRole("button", { name: "Update password" }));

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent(
      "New password must be at least 9 characters.",
    );
    expect(screen.getByLabelText("New password")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    expect(screen.getByLabelText("New password")).toHaveAttribute(
      "aria-describedby",
      expect.stringContaining(alert.id),
    );
    // Field errors stay inline (design-system §3.7); no toast repeats them.
    expect(showValidationErrorMock).not.toHaveBeenCalled();
    expect(screen.getByLabelText("New password")).toHaveFocus();
    expect(requestsFor(fetchMock, "PUT", "/api/user/password")).toHaveLength(0);
  });

  it("exposes mismatched password validation to assistive technology", async () => {
    const user = userEvent.setup();
    const { fetchMock } = await renderAccountRoute();

    await user.type(screen.getByLabelText("Current password"), "CurrentPass123");
    await user.type(screen.getByLabelText("New password"), "NewPassword123");
    await user.type(
      screen.getByLabelText("Confirm new password"),
      "DifferentPassword123",
    );
    await user.click(screen.getByRole("button", { name: "Update password" }));

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Passwords do not match.");
    expect(screen.getByLabelText("Confirm new password")).toHaveAttribute(
      "aria-invalid",
      "true",
    );
    expect(screen.getByLabelText("Confirm new password")).toHaveAttribute(
      "aria-describedby",
      expect.stringContaining(alert.id),
    );
    // Field errors stay inline (design-system §3.7); no toast repeats them.
    expect(showValidationErrorMock).not.toHaveBeenCalled();
    expect(screen.getByLabelText("Confirm new password")).toHaveFocus();
    expect(requestsFor(fetchMock, "PUT", "/api/user/password")).toHaveLength(0);
  });

  // An aria-label used to rename most of these ("Your display name" over a
  // visible "Name"), so what was seen was not what was announced or spoken
  // to voice control (WCAG 2.5.3).
  it("names every field by the label shown beside it", async () => {
    await renderAccountRoute();

    for (const name of ["Email", "Name", "Image URL"]) {
      const field = screen.getByRole("textbox", { name });
      expect(field).not.toHaveAttribute("aria-label");
    }
    for (const name of [
      "Current password",
      "New password",
      "Confirm new password",
    ]) {
      expect(screen.getByLabelText(name)).not.toHaveAttribute("aria-label");
    }
    // Two labels name the file input: the field label and the button over it.
    const upload = screen.getByLabelText("Upload image");
    expect(upload).toHaveAccessibleName("Upload image Choose file");
    expect(upload).toHaveAccessibleDescription(
      "JPEG, PNG, GIF or WebP, up to 20 MB.",
    );
  });

  it("gives the new password the short hint, above the input", async () => {
    await renderAccountRoute();

    const input = screen.getByLabelText("New password");
    expect(input).toHaveAccessibleDescription("At least 9 characters.");
    const hint = screen.getByText("At least 9 characters.");
    expect(
      hint.compareDocumentPosition(input) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(screen.queryByText(/UTF-8/)).toBeNull();
  });

  // The file dialog hands focus back to the input. Disabled for the length
  // of the upload, the input could not keep it.
  it("keeps the upload input focusable while a file uploads", async () => {
    const upload = deferredResponse();
    const { fetchMock } = await renderAccountRoute(testUser(), {
      uploadResponse: upload.promise,
    });
    const input = screen.getByLabelText("Upload image");
    const file = new File(["image"], "avatar.png", { type: "image/png" });

    input.focus();
    fireEvent.change(input, { target: { files: [file] } });

    await waitFor(() => expect(input).toHaveAttribute("aria-disabled", "true"));
    expect(input).toBeEnabled();
    expect(input).toHaveFocus();
    // A press meanwhile does not open the file dialog again.
    expect(fireEvent.click(input)).toBe(false);
    // A second file dropped on it meanwhile starts no second upload.
    fireEvent.change(input, { target: { files: [file] } });
    expect(requestsFor(fetchMock, "POST", "/api/user/avatar/upload")).toHaveLength(
      1,
    );

    upload.resolve(
      jsonResponse(apiSuccess({ user: testUser() })),
    );
    await waitFor(() => expect(input).not.toHaveAttribute("aria-disabled"));
    expect(input).toHaveFocus();
  });

  it("exposes invalid avatar upload validation to assistive technology", async () => {
    const { fetchMock } = await renderAccountRoute();
    const upload = screen.getByLabelText("Upload image");
    const file = new File(["not an image"], "avatar.txt", {
      type: "text/plain",
    });

    fireEvent.change(upload, { target: { files: [file] } });

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent(
      "That file type is not supported. Use JPEG, PNG, GIF or WebP.",
    );
    expect(upload).toHaveAttribute("aria-invalid", "true");
    expect(upload).toHaveAttribute(
      "aria-describedby",
      expect.stringContaining(alert.id),
    );
    // Field errors stay inline (design-system §3.7); no toast repeats them.
    expect(showValidationErrorMock).not.toHaveBeenCalled();
    expect(upload).toHaveFocus();
    expect(requestsFor(fetchMock, "POST", "/api/user/avatar/upload")).toHaveLength(
      0,
    );
  });

  // The page says what this person's tabs hold: a non-admin has no server
  // settings and no users to manage.
  it("describes Settings by what a non-admin can change", async () => {
    await renderAccountRoute();

    expect(
      screen.getByRole("heading", { level: 1, name: "Settings" }),
    ).toBeInTheDocument();
    expect(
      screen.getByText("Manage your account and playback."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/and users/)).toBeNull();
  });

  it("sits in the shared Settings column", async () => {
    await renderAccountRoute();

    const card = screen
      .getByRole("heading", { name: "Profile information" })
      .closest('[data-slot="card"]');
    expect(card?.parentElement).toHaveClass("max-w-5xl", "space-y-6");
  });

  // Removals in a danger area are outlined, not filled (design-system §3.7):
  // the filled red button is the one inside the confirmation.
  it("offers account deletion as an outlined destructive action", async () => {
    await renderAccountRoute();

    expect(
      screen.getByRole("heading", { level: 2, name: "Danger zone" }),
    ).toHaveClass("text-destructive");
    expect(
      screen.getByRole("button", { name: "Delete account" }),
    ).toHaveAttribute("data-variant", "outline-destructive");
  });

  it("hides the danger zone from admin accounts", async () => {
    await renderAccountRoute(testUser({ is_admin: true }));

    expect(
      screen.queryByRole("heading", { name: "Danger zone" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Delete account" }),
    ).not.toBeInTheDocument();
  });

  it("deletes the account without calling logout after the session is destroyed", async () => {
    const user = userEvent.setup();
    const { fetchMock, router, queryClient } = await renderAccountRoute();

    await user.click(screen.getByRole("button", { name: "Delete account" }));
    const dialog = screen.getByRole("dialog", { name: "Delete account" });
    const confirmation = within(dialog).getByLabelText(
      "Type DELETE to confirm",
    );
    await user.type(confirmation, "delete");

    expect(confirmation).toHaveAttribute("aria-invalid", "true");
    expect(
      within(dialog).getByRole("button", { name: "Delete account" }),
    ).toBeDisabled();

    await user.clear(confirmation);
    await user.type(confirmation, "DELETE");
    await user.click(
      within(dialog).getByRole("button", { name: "Delete account" }),
    );

    await waitFor(() =>
      expect(router.state.location.pathname).toBe("/login"),
    );
    expect(requestsFor(fetchMock, "DELETE", "/api/user")).toHaveLength(1);
    expect(requestsFor(fetchMock, "DELETE", "/api/auth/logout")).toHaveLength(0);
    // The reader ended this session on purpose; it is no expiry to announce.
    expect(showInfoMock).not.toHaveBeenCalled();
    // The login guard knows the session is gone, so nothing asks for the
    // user again (that 401 used to land in the cache under the old page),
    // and nothing the deleted account loaded stays cached.
    await waitFor(() => {
      expect(queryClient.getQueryCache().getAll()).toEqual([]);
    });
    const requests = capturedRequests(fetchMock);
    const deleteIndex = requests.findIndex(
      request => request.method === "DELETE" && request.url === "/api/user",
    );
    expect(
      requests
        .slice(deleteIndex)
        .filter(request => request.url === "/api/auth/user"),
    ).toEqual([]);
  });

  it.each([
    // The email field's maxlength already stops a longer address.
    { field: "Email", value: "", error: "Email is required." },
    { field: "Name", value: "   ", error: "Name is required." },
    {
      field: "Name",
      value: "n".repeat(USER_NAME_MAX_LENGTH + 1),
      error: `Name must be ${USER_NAME_MAX_LENGTH} characters or less.`,
    },
  ])("keeps an invalid $field on its field: $error", async ({ field, value, error }) => {
    const user = userEvent.setup();
    const { fetchMock } = await renderAccountRoute();

    const input = screen.getByLabelText(field);
    await user.clear(input);
    // Typing a hundred characters one by one is slow; paste them.
    if (value) {
      input.focus();
      await user.paste(value);
    }
    // Editing left focus on the input; move it so only the form can put it back.
    screen.getByRole("button", { name: "Save profile" }).focus();
    expect(input).not.toHaveFocus();
    fireEvent.submit(input.closest("form")!);

    expect(await screen.findByText(error)).toBeInTheDocument();
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveFocus();
    expect(
      capturedRequests(fetchMock).filter(request => request.method === "PUT"),
    ).toEqual([]);
  });

  it("keeps a refused email on its field and still saves a valid name", async () => {
    const user = userEvent.setup();
    const { fetchMock } = await renderAccountRoute(testUser(), {
      acceptName: true,
      emailResponse: jsonResponse(apiFailure("email is already in use"), 409),
    });

    const email = screen.getByLabelText("Email");
    await user.clear(email);
    await user.type(email, "fox@example.com");
    const name = screen.getByLabelText("Name");
    await user.clear(name);
    await user.type(name, "Fox Mulder");
    await user.click(screen.getByRole("button", { name: "Save profile" }));

    await waitFor(() =>
      expect(showSuccessMock).toHaveBeenCalledWith("Name updated successfully"),
    );
    expect(email).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByText("email is already in use")).toBeInTheDocument();
    expect(showActionFailedMock).toHaveBeenCalledWith(
      "update email",
      expect.objectContaining({ status: 409 }),
    );
    expect(requestsFor(fetchMock, "PUT", "/api/user/name")).toEqual([
      expect.objectContaining({ body: { name: "Fox Mulder" } }),
    ]);
  });

  it("asks for an image URL before Set URL sends one", async () => {
    const user = userEvent.setup();
    const { fetchMock } = await renderAccountRoute();

    await user.click(screen.getByRole("button", { name: "Set URL" }));

    expect(screen.getByText("Avatar URL is required.")).toBeInTheDocument();
    expect(screen.getByLabelText("Image URL")).toHaveFocus();
    expect(requestsFor(fetchMock, "PUT", "/api/user/avatar")).toEqual([]);
  });

  it("refuses an image over 20 MB before uploading it", async () => {
    const { fetchMock } = await renderAccountRoute();
    const upload = screen.getByLabelText("Upload image");
    const file = new File(["image"], "huge.png", { type: "image/png" });
    Object.defineProperty(file, "size", { value: 20 * 1024 * 1024 + 1 });

    fireEvent.change(upload, { target: { files: [file] } });

    expect(screen.getByRole("alert")).toHaveTextContent(
      "That file is too large. The limit is 20 MB.",
    );
    expect(upload).toHaveFocus();
    expect(requestsFor(fetchMock, "POST", "/api/user/avatar/upload")).toEqual([]);
  });

  it("keeps an upload the server refuses on the upload field", async () => {
    await renderAccountRoute(testUser(), {
      uploadResponse: jsonResponse(apiFailure("image could not be decoded"), 400),
    });
    const upload = screen.getByLabelText("Upload image");
    const file = new File(["image"], "avatar.png", { type: "image/png" });

    fireEvent.change(upload, { target: { files: [file] } });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "image could not be decoded",
    );
    expect(upload).toHaveAttribute("aria-invalid", "true");
    expect(showActionFailedMock).toHaveBeenCalledWith(
      "upload avatar",
      expect.objectContaining({ status: 400 }),
    );
    expect(showSuccessMock).not.toHaveBeenCalled();
  });

  it("stays signed in, with the dialog open to try again, when the deletion fails", async () => {
    const user = userEvent.setup();
    const { router } = await renderAccountRoute(testUser(), {
      deleteResponse: jsonResponse(apiFailure("internal error"), 500),
    });

    await user.click(screen.getByRole("button", { name: "Delete account" }));
    const dialog = screen.getByRole("dialog", { name: "Delete account" });
    await user.type(within(dialog).getByLabelText("Type DELETE to confirm"), "DELETE");
    await user.click(within(dialog).getByRole("button", { name: "Delete account" }));

    await waitFor(() =>
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "delete account",
        expect.objectContaining({ status: 500 }),
      ),
    );
    await expectDialogReleased(dialog, "Delete account");
    expect(router.state.location.pathname).toBe("/settings/account");
    expect(showSuccessMock).not.toHaveBeenCalled();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(dialog).not.toBeInTheDocument());

    // Opened again, the confirmation starts empty.
    await user.click(screen.getByRole("button", { name: "Delete account" }));
    expect(
      within(screen.getByRole("dialog", { name: "Delete account" })).getByLabelText(
        "Type DELETE to confirm",
      ),
    ).toHaveValue("");
  });

  it("does not end the next reader's session with a late deletion", async () => {
    const user = userEvent.setup();
    const held = deferredResponse();
    const { router } = await renderAccountRoute(testUser(), { deleteResponse: held.promise });

    await user.click(screen.getByRole("button", { name: "Delete account" }));
    const dialog = screen.getByRole("dialog", { name: "Delete account" });
    await user.type(within(dialog).getByLabelText("Type DELETE to confirm"), "DELETE{Enter}");
    await within(dialog).findByRole("button", { name: "Deleting..." });

    forgetEndedSession();
    held.resolve(jsonResponse(apiSuccess({})));
    await within(dialog).findByRole("button", { name: "Delete account" });
    expect(showSuccessMock).not.toHaveBeenCalled();
    expect(router.state.location.pathname).toBe("/settings/account");
  });

  it("keeps the delete dialog open while the deletion runs", async () => {
    const user = userEvent.setup();
    const held = deferredResponse();
    await renderAccountRoute(testUser(), { deleteResponse: held.promise });

    await user.click(screen.getByRole("button", { name: "Delete account" }));
    const dialog = screen.getByRole("dialog", { name: "Delete account" });
    const confirm = within(dialog).getByLabelText("Type DELETE to confirm");
    await user.type(confirm, "DELETE{Enter}");
    await expectDialogHeld(user, dialog, "Deleting...", { focus: confirm });
    expect(confirm).toHaveAttribute("readonly");

    held.resolve(jsonResponse(apiFailure("internal server error"), 500));
    await expectDialogReleased(dialog, "Delete account");
  });
});
