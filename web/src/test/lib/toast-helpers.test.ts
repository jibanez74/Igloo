import { describe, expect, it, vi } from "vitest";
import { apiFailure } from "../helpers/api";

const toastError = vi.fn();

vi.mock("sonner", () => ({ toast: { error: (...args: unknown[]) => toastError(...args) } }));

const { showActionFailed } = await import("@/lib/toast-helpers");

describe("showActionFailed", () => {
  it("keeps a server-worded client error as the description", () => {
    showActionFailed("create user", apiFailure("A user with that email already exists.", 409));

    expect(toastError).toHaveBeenCalledWith("Failed to create user", {
      description: "A user with that email already exists.",
    });
  });

  it("drops a server error constant instead of showing it", () => {
    showActionFailed("save settings", apiFailure("internal_error", 500));

    expect(toastError).toHaveBeenCalledWith("Failed to save settings", undefined);
  });

  it("drops the client's canned 404 text", () => {
    showActionFailed(
      "delete playlist",
      apiFailure("404 - The resource you requested was not found.", 404),
    );

    expect(toastError).toHaveBeenCalledWith("Failed to delete playlist", undefined);
  });

  it("passes a caller-worded string through", () => {
    showActionFailed("play album", "Couldn’t reach the album.");

    expect(toastError).toHaveBeenCalledWith("Failed to play album", {
      description: "Couldn’t reach the album.",
    });
  });
});
