import { describe, it, vi } from "vitest";
import { apiRequest } from "@/lib/api";

// setup.ts fails a test from its afterEach; it.fails passes only if it does.
describe("test setup guards", () => {
  it.fails("fail a test that logs an unexpected console.error", () => {
    console.error("setup-guards probe: this error is expected");
  });

  it.fails("fail a test that logs an unexpected console.warn", () => {
    console.warn("setup-guards probe: this warning is expected");
  });

  it.fails("fail a test whose request no fetch stub answered", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    await apiRequest("/api/setup-guards-probe");
  });
});
