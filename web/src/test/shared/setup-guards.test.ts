import { describe, it, onTestFinished, vi } from "vitest";
import { apiRequest } from "@/lib/api";

// As a module that keeps its own reference would.
const fetchAtImport = globalThis.fetch;

// setup.ts fails a test from its hooks; it.fails passes only if it does.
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

  it.fails("fail a request through fetch taken at import", async () => {
    await fetchAtImport("/api/setup-guards-probe").catch(() => {});
  });

  it("leave output after a test's own check to the next test", () => {
    onTestFinished(() => {
      console.error("setup-guards probe: this late error is expected");
    });
  });

  it.fails("fail the test after output that landed between tests", () => {});
});
