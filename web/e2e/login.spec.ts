import { expect, test, type BrowserIssueOptions } from "./e2e-test";
import type { BrowserContext, Locator, Page, Response } from "@playwright/test";

import { readE2EEnv, requireRealInstance } from "./e2e-env";
import { isApiResourceEcho, isSessionEndedResponse } from "./e2e-browser-issues";
import { readJSON } from "./e2e-api";
import { loginPageViaApi, submitLogin } from "./e2e-auth";
import {
  auditResponsiveControls,
  expectNoHorizontalOverflow,
  expectPageHasNoHorizontalScroll,
  VIEWPORTS,
} from "./e2e-layout";
import { decodePng } from "./visual/png";

function isExpectedLoggedOutAuthResponse(response: Response) {
  return response.status() === 401 && response.url().includes("/api/auth/user");
}

function isExpectedInvalidLoginResponse(response: Response) {
  return (
    response.status() === 401 &&
    response.url().includes("/api/auth/login") &&
    response.request().method() === "POST"
  );
}

// Only a real instance without a TMDB key answers this 503; the mock always
// serves in-theaters data.
function isExpectedInTheatersUnavailableResponse(response: Response) {
  const url = new URL(response.url());

  return (
    response.status() === 503 &&
    response.request().method() === "GET" &&
    url.pathname === "/api/tmdb/movies/in-theaters"
  );
}

/** What every login test drives on purpose; a test adds its own with `browserIssues.ignore`. */
const loginIssueRules: BrowserIssueOptions = {
  // ignoreResponse judges every failed /api/ response; the browser's console
  // echo of each one adds nothing.
  ignoreConsole: (_type, text, message) => isApiResourceEcho(text, message),
  ignoreResponse: response =>
    isExpectedLoggedOutAuthResponse(response) ||
    isExpectedInTheatersUnavailableResponse(response),
};

/** The URL is `pathname` on the app's own origin, whatever its query. */
function appPath(pathname: string) {
  const origin = new URL(readE2EEnv().baseURL).origin;
  return (url: URL) => url.origin === origin && url.pathname === pathname;
}

async function expectUnauthenticated(context: BrowserContext) {
  const response = await context.request.get("/api/auth/user", {
    failOnStatusCode: false,
  });

  expect(response.status()).toBe(401);

  const body = await readJSON<unknown>(response);
  expect(body.error, body.message).toBe(true);
}

async function expectAuthenticated(context: BrowserContext) {
  const response = await context.request.get("/api/auth/user", {
    failOnStatusCode: false,
  });

  expect(response.status()).toBe(200);

  const body = await readJSON<unknown>(response);
  expect(body.error, body.message).toBe(false);
}

async function expectLoginControls(page: Page) {
  await expect(page.getByLabel("Email")).toBeVisible();
  await expect(page.getByLabel("Password", { exact: true })).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Show password" }),
  ).toBeVisible();
  await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();
}

async function boxOf(locator: Locator) {
  const box = await locator.boundingBox();
  if (!box) throw new Error("the element to measure has no box");
  return box;
}

type Rgb = [number, number, number];

/** WCAG 2.x contrast ratio of two sRGB pixels. */
function pixelContrast(a: Rgb, b: Rgb) {
  const luminance = (pixel: Rgb) => {
    const [r, g, b] = pixel.map(value => {
      const channel = value / 255;
      return channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const [dark, light] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (light + 0.05) / (dark + 0.05);
}

const RING_WIDTH_PX = 3;
const FIELD_BORDER_PX = 1;
const RING_GAP_PX = 3;

/**
 * The focused control's ring keeps a gap from the field's border and stands
 * out from its surface (§1.7). The ring is inset, so the control's own box is
 * its outer edge. The colours come from the rendered page, since the field is
 * translucent over a photograph.
 */
async function expectRingOnField(page: Page, control: Locator, field: Locator, state: string) {
  await expect(control).toBeFocused();
  const inner = await boxOf(control);
  const outer = await boxOf(field);
  const gaps = {
    top: inner.y - outer.y,
    right: outer.x + outer.width - (inner.x + inner.width),
    bottom: outer.y + outer.height - (inner.y + inner.height),
  };
  for (const [side, gap] of Object.entries(gaps)) {
    expect(gap, `${state}: gap between ring and border at the ${side}`).toBeGreaterThanOrEqual(
      RING_GAP_PX + FIELD_BORDER_PX,
    );
  }

  // Finishes the ring's transition, so its colour is the settled one.
  const shot = decodePng(await page.screenshot({ animations: "disabled", scale: "css" }));
  const pixelAt = (x: number, y: number): Rgb => {
    const at = (Math.floor(y) * shot.width + Math.floor(x)) * shot.channels;
    return [shot.data[at], shot.data[at + 1], shot.data[at + 2]];
  };
  const middle = inner.y + inner.height / 2;
  const ring = pixelAt(inner.x + RING_WIDTH_PX / 2, middle);
  // Further out than a ring drawn outside the control would reach: one there
  // leaves both samples on the bare field, and fails.
  const surface = pixelAt(inner.x - RING_WIDTH_PX - 4, middle);
  expect(
    pixelContrast(ring, surface),
    `${state}: ring ${ring.join()} against field ${surface.join()}`,
  ).toBeGreaterThanOrEqual(3);
}

test.describe("Login screen", () => {
  test.use({ browserIssueOptions: loginIssueRules });

  // What needs a real browser: where focus lands on load, the tab order, and
  // that the browser's own validation stays out of the way. The messages,
  // the password toggle and the field attributes are unit tests
  // (src/test/app/login-route.test.tsx).
  test("focuses the email, tabs through the form, and validates an empty one itself", async ({
    page,
    context,
  }) => {
    let loginRequests = 0;

    page.on("request", request => {
      if (
        request.url().includes("/api/auth/login") &&
        request.method() === "POST"
      ) {
        loginRequests += 1;
      }
    });

    await page.goto("/login");
    await expectLoginControls(page);

    const email = page.getByLabel("Email");
    const password = page.getByLabel("Password", { exact: true });

    await expect(email).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(password).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(
      page.getByRole("button", { name: "Show password" }),
    ).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(page.getByRole("button", { name: "Sign in" })).toBeFocused();

    await page.keyboard.press("Enter");

    // Inline, app-styled validation rather than the browser's bubble (§3.7):
    // a form the browser validated would never reach the app's handler.
    await expect(page.getByText("Email is required.")).toBeVisible();
    await expect(page.getByText("Password is required.")).toBeVisible();
    await expect(email).toBeFocused();
    await expect(page).toHaveURL(appPath("/login"));

    await expectUnauthenticated(context);
    expect(loginRequests, "an invalid form should not submit").toBe(0);
  });

  test("sets both validation messages at the form type scale on a small phone", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 360, height: 800 });
    await page.goto("/login");
    await expectLoginControls(page);
    await page.getByRole("button", { name: "Sign in" }).click();

    for (const message of ["Email is required.", "Password is required."]) {
      const error = page.getByRole("alert").filter({ hasText: message });
      await expect(error).toBeVisible();
      await expect(error).toHaveCSS("font-size", "14px");
      await expectNoHorizontalOverflow(error, message);
    }
    await expectPageHasNoHorizontalScroll(page);
  });

  for (const theme of ["light", "dark"]) {
    test(`rings the visibility control clear of its field in ${theme}`, async ({ page }) => {
      await page.addInitScript(value => localStorage.setItem("igloo-theme", value), theme);
      await page.setViewportSize(VIEWPORTS.phone);
      // The card's entrance would still be moving the boxes measured here.
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.goto("/login");
      await expectLoginControls(page);

      const email = page.getByLabel("Email");
      const password = page.getByLabel("Password", { exact: true });
      const eye = page.getByRole("button", { name: "Show password" });
      const signIn = page.getByRole("button", { name: "Sign in" });

      await expect(email).toBeFocused();
      await page.keyboard.press("Tab");
      await page.keyboard.press("Tab");
      await expectRingOnField(page, eye, password, "normal");

      await page.keyboard.press("Tab");
      await expect(signIn).toBeFocused();
      await page.keyboard.press("Enter");
      await expect(password).toHaveAttribute("aria-invalid", "true");
      await expect(email).toBeFocused();
      await page.keyboard.press("Tab");
      await expect(password).toBeFocused();
      await page.keyboard.press("Tab");
      await expectRingOnField(page, eye, password, "invalid");

      await page.keyboard.press("Tab");
      await expect(signIn).toBeFocused();
      await page.keyboard.press("Shift+Tab");
      await expect(eye).toBeFocused();
      await page.keyboard.press("Shift+Tab");
      await expect(password).toBeFocused();
      await page.keyboard.press("Shift+Tab");
      await expect(email).toBeFocused();
    });
  }

  test("a tap beside the visibility control places the caret in the field", async ({ page }) => {
    await page.goto("/login");
    await expectLoginControls(page);
    const password = page.getByLabel("Password", { exact: true });
    const eyeBox = await boxOf(page.getByRole("button", { name: "Show password" }));

    await page.mouse.click(eyeBox.x - 4, eyeBox.y + eyeBox.height / 2);

    await expect(password).toBeFocused();
    await expect(password).toHaveAttribute("type", "password");
  });

  test("shows login failure without creating a session", async ({
    page,
    context,
    browserIssues,
  }) => {
    requireRealInstance("the mock server's credential check is its own code");
    const env = readE2EEnv();
    browserIssues.ignore({ ignoreResponse: isExpectedInvalidLoginResponse });

    await page.goto("/login");
    await expectLoginControls(page);

    const loginResponse = await submitLogin(
      page,
      env.email,
      "WrongPassword",
    );
    expect(loginResponse.status()).toBe(401);

    const loginBody = await readJSON<unknown>(loginResponse);
    expect(loginBody.error, loginBody.message).toBe(true);

    await expect(page).toHaveURL(appPath("/login"));
    await expect(
      page
        .getByRole("region", { name: /^Notifications/ })
        .getByText("Login failed"),
    ).toBeVisible();
    await expect(page.getByLabel("Email")).toBeEnabled();
    await expect(page.getByLabel("Password", { exact: true })).toBeEnabled();
    await expect(page.getByRole("button", { name: "Sign in" })).toBeEnabled();
    await expectUnauthenticated(context);
  });

  test("signs in through the UI, follows a safe redirect, and skips the form once signed in", async ({
    page,
    context,
  }) => {
    const env = readE2EEnv();
    await page.goto("/login?redirect=/settings/account");
    await expectLoginControls(page);

    const loginResponse = await submitLogin(page, env.email, env.password);
    expect(loginResponse.status()).toBe(200);

    const loginBody = await readJSON<unknown>(loginResponse);
    expect(loginBody.error, loginBody.message).toBe(false);

    await expect(page).toHaveURL(appPath("/settings/account"));
    await expect(page.getByText("Profile information")).toBeVisible();
    await expectAuthenticated(context);

    await page.goto("/login?redirect=/settings/account");
    await expect(page).toHaveURL(appPath("/settings/account"));
    await expect(page.getByText("Profile information")).toBeVisible();
  });

  test("logs out through the sidebar and blocks protected routes", async ({
    page,
    context,
  }) => {
    await loginPageViaApi(page);
    await page.goto("/settings/account");
    await expect(page.getByText("Profile information")).toBeVisible();

    const logoutResponsePromise = page.waitForResponse(
      response =>
        response.url().includes("/api/auth/logout") &&
        response.request().method() === "DELETE",
    );

    // Logout lives in the account menu at the foot of the sidebar.
    await page.getByRole("button", { name: /^Account: / }).click();
    await page.getByRole("menuitem", { name: "Logout" }).click();

    const logoutResponse = await logoutResponsePromise;
    expect(logoutResponse.status()).toBe(200);

    const logoutBody = await readJSON<unknown>(logoutResponse);
    expect(logoutBody.error, logoutBody.message).toBe(false);

    // Logout itself leaves for the sign-in page, which then leads Home (the
    // search's default). A shell that stayed put would get there anyway,
    // through the 401s of its next requests, but as an expired session: back
    // to this page, with a notice.
    await expect(page).toHaveURL(appPath("/login"));
    await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();
    expect(new URL(page.url()).searchParams.get("redirect")).toBe("/");
    await expect(page.getByText("You've been signed out.")).toHaveCount(0);
    await expectUnauthenticated(context);

    await page.goto("/settings/account");
    await expect(page).toHaveURL(appPath("/login"));
    await expect
      .poll(() => new URL(page.url()).searchParams.get("redirect"))
      .toBe("/settings/account");
  });

  // Clearing the cookie stands in for the server ending the session (expiry,
  // a password change elsewhere): every request after it is a 401.
  test("sends a reader whose session ended on a navigation to log in, then back", async ({
    page,
    context,
    browserIssues,
  }) => {
    const env = readE2EEnv();
    browserIssues.ignore({ ignoreResponse: isSessionEndedResponse });

    await loginPageViaApi(page);
    await page.goto("/settings/account");
    await expect(page.getByText("Profile information")).toBeVisible();

    await context.clearCookies();
    await page.getByRole("link", { name: "Movies" }).click();

    await expect(page).toHaveURL(appPath("/login"));
    await expect
      .poll(() => new URL(page.url()).searchParams.get("redirect"))
      .toBe("/movies");
    await expect(page.getByText("You've been signed out.")).toBeVisible();

    const loginResponse = await submitLogin(page, env.email, env.password);
    expect(loginResponse.status()).toBe(200);
    await expect(page).toHaveURL(appPath("/movies"));
  });

  test("signs out when a request on the open page hears the session ended", async ({
    page,
    context,
    browserIssues,
  }) => {
    const env = readE2EEnv();
    browserIssues.ignore({ ignoreResponse: isSessionEndedResponse });

    await loginPageViaApi(page);
    await page.goto("/settings/account");
    await expect(page.getByText("Profile information")).toBeVisible();

    await context.clearCookies();
    // Opening the bell fetches the notification list, with no navigation.
    await page.getByRole("button", { name: /^Notifications/ }).click();

    await expect(page).toHaveURL(appPath("/login"));
    await expect
      .poll(() => new URL(page.url()).searchParams.get("redirect"))
      .toBe("/settings/account");
    await submitLogin(page, env.email, env.password);
    await expect(page).toHaveURL(appPath("/settings/account"));
    await expect(page.getByText("Profile information")).toBeVisible();
  });

  test("is responsive and keeps screen reader support at each viewport", async ({
    page,
  }) => {
    await auditResponsiveControls(page, {
      ready: async () => {
        await page.goto("/login");
        await expectLoginControls(page);
      },
      minFontPx: 12,
    });
  });
});
