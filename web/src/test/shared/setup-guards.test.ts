import { describe, expect, it, onTestFinished, vi } from "vitest";
import { apiRequest } from "@/lib/api";

// Vitest's window.console aliases the guarded global, unlike jsdom's own console.
declare const jsdom: { window: { console: Console } };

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
  it.fails("fail a test that calls an unimplemented media method", () => {
    document.createElement("video").load();
  });

  for (const level of ["error", "warn"] as const) {
    // eslint-disable-next-line vitest/expect-expect -- the end-of-test check asserts
    it.fails(`fail a test that logs through jsdom's console.${level}`, () => {
      jsdom.window.console[level]("setup-guards probe: expected jsdom output");
    });

    it(`forwards jsdom's console.${level} once to an intentional spy`, () => {
      const spy = vi.spyOn(console, level).mockImplementation(() => {});
      jsdom.window.console[level]("probe %s", level);
      expect(spy).toHaveBeenCalledExactlyOnceWith("probe %s", level);
    });
  }

  it("forwards an unimplemented media method once to a console.error spy", () => {
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    document.createElement("audio").pause();
    expect(spy).toHaveBeenCalledExactlyOnceWith(
      expect.stringMatching(/Not implemented: .*HTMLMediaElement.*pause/),
    );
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
