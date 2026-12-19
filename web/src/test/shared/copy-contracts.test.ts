import { describe, expect, it } from "vitest";
import { appSourceFiles } from "../helpers/public-files";

/**
 * Failure copy names what did not work and stops (design-system §3.4). It
 * neither prescribes a retry, which the Try again control or the user's next
 * press already carries, nor guesses a cause that `apiRequest` cannot know.
 */
const BANNED_FAILURE_PHRASES = [/please try again/i, /check your connection/i];

describe("failure copy contract", () => {
  it("keeps retry advice and guessed causes out of every source file", () => {
    const sourceFiles = appSourceFiles({ withRouteTree: true });

    const violations: string[] = [];
    for (const { name, source } of sourceFiles) {
      source.split("\n").forEach((line, index) => {
        if (BANNED_FAILURE_PHRASES.some((phrase) => phrase.test(line))) {
          violations.push(`${name}:${index + 1}: ${line.trim()}`);
        }
      });
    }

    expect(sourceFiles.length).toBeGreaterThan(100);
    expect(violations).toEqual([]);
  });
});
