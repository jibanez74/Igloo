import type { ReactNode } from "react";
import { vi } from "vitest";

type LinkStubProps = {
  children: ReactNode;
  disabled?: boolean;
  params?: Record<string, string | undefined>;
  search?: unknown;
  to?: string;
};

// A Link rendered without a router: the href carries the resolved path
// params and data-search the search the component passed, so a test can
// assert both without booting the route tree.
function AnchorLink({ children, disabled, params, search, to, ...props }: LinkStubProps) {
  const href =
    typeof to === "string"
      ? Object.entries(params ?? {}).reduce(
          (path, [key, value]) => path.replace(`$${key}`, value ?? ""),
          to,
        )
      : "#";

  // Disabled as the real Link is: no href, and said to be unavailable.
  return (
    <a
      href={disabled ? undefined : href}
      role={disabled ? "link" : undefined}
      aria-disabled={disabled || undefined}
      data-search={JSON.stringify(search ?? null)}
      {...props}
    >
      {children}
    </a>
  );
}

/**
 * Module factory for suites that render without a router: the real module
 * with `overrides` swapped in, such as a `useNavigate` the test spies on.
 *
 *   vi.mock("@tanstack/react-router", async () =>
 *     (await import("../helpers/router-link-mock")).routerWith({
 *       useNavigate: () => mocks.navigate,
 *     }),
 *   );
 */
type RouterModule = typeof import("@tanstack/react-router");

/**
 * Stand-ins for router exports. They are typed loosely: a stub `useRouter` or
 * `createFileRoute` returns only what the suite reads, never the generic API.
 */
type RouterOverrides = Partial<Record<keyof RouterModule, unknown>>;

export async function routerWith(overrides: RouterOverrides) {
  const actual = await vi.importActual<RouterModule>("@tanstack/react-router");

  return { ...actual, ...overrides } as RouterModule;
}

/**
 * Module factory for component suites that render Links without a router:
 *
 *   vi.mock("@tanstack/react-router", async () =>
 *     (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
 *   );
 */
export async function routerWithAnchorLinks(overrides: RouterOverrides = {}) {
  // One page that never changes, for what asks where the reader is.
  const router = { state: { location: { pathname: "/" } } };
  return routerWith({ Link: AnchorLink, useRouter: () => router, ...overrides });
}

/** The search a stubbed Link was rendered with. */
export function linkSearch(link: HTMLElement): unknown {
  return JSON.parse(link.getAttribute("data-search") ?? "null");
}
