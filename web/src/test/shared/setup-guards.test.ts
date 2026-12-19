import { describe, it, onTestFinished, vi } from "vitest";
import { apiRequest } from "@/lib/api";

// As a module that keeps its own reference would.
const fetchAtImport = globalThis.fetch;

// setup.ts fails a test from its hooks; it.fails passes only if it does.
describe("test setup guards", () => {
  // eslint-disable-next-line vitest/expect-expect -- the end-of-test check asserts
  it.fails("fail a test that logs an unexpected console.error", () => {
    console.error("setup-guards probe: this error is expected");
  });

  // eslint-disable-next-line vitest/expect-expect -- the end-of-test check asserts
  it.fails("fail a test that logs an unexpected console.warn", () => {
    console.warn("setup-guards probe: this warning is expected");
  });

  // eslint-disable-next-line vitest/expect-expect -- the end-of-test check asserts
  it.fails("fail a test whose request no fetch stub answered", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    await apiRequest("/api/setup-guards-probe");
  });

  // eslint-disable-next-line vitest/expect-expect -- the end-of-test check asserts
  it.fails("fail a request through fetch taken at import", async () => {
    await fetchAtImport("/api/setup-guards-probe").catch(() => {});
  });

  // eslint-disable-next-line vitest/expect-expect -- the end-of-test check asserts
  it.fails("fail a test whose own onTestFinished callback logs", () => {
    onTestFinished(() => {
      console.error("setup-guards probe: this late error is expected");
    });
  });
});
