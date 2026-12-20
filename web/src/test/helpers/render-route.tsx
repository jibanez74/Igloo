// Kept separate from helpers/render.tsx on purpose: importing the generated
// route tree evaluates every route module, which breaks suites that mock
// @tanstack/react-router. Only full-router tests should pull this in.

import type { ReactElement, ReactNode } from "react";
import type { QueryClient } from "@tanstack/react-query";
import { QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRouter,
} from "@tanstack/react-router";
import { act, render, waitFor } from "@testing-library/react";
import { afterEach, expect } from "vitest";
import { routeTree } from "@/routeTree.gen";
import { createTestQueryClient } from "./render";

const routers = new Set<{ state: { status: string } }>();

// A test may end as soon as a navigation's URL changes, while the destination
// route still loads. Left running, that load can land after the file's jsdom
// is torn down, an unhandled error that only shows on a loaded machine. This
// file's afterEach runs before setup.ts unmounts the tree, so the load can
// still commit, and the strict harness then sees the destination's requests.
afterEach(async () => {
  const pending = [...routers];
  routers.clear();
  for (const router of pending) {
    await waitFor(() => expect(router.state.status).toBe("idle"), {
      timeout: 5000,
    });
  }
});

/**
 * Boots the real route tree at `initialEntry` and renders it. Loaders run
 * before render (via `router.load()`), so callers must stub `fetch` first.
 *
 * `wrapper` nests extra providers between the QueryClientProvider and the
 * router, for routes that read from a context the app shell normally supplies.
 */
export async function renderRoute(
  initialEntry: string,
  options?: {
    queryClient?: QueryClient;
    wrapper?: (children: ReactNode) => ReactElement;
  },
) {
  const queryClient = options?.queryClient ?? createTestQueryClient();
  const history = createMemoryHistory({
    initialEntries: [initialEntry],
  });
  const router = createRouter({
    routeTree,
    context: {
      queryClient,
    },
    history,
  });
  routers.add(router);

  await act(async () => {
    await router.load();
  });

  const routerElement = (
    <RouterProvider router={router} context={{ queryClient }} />
  );

  const view = render(
    <QueryClientProvider client={queryClient}>
      {options?.wrapper ? options.wrapper(routerElement) : routerElement}
    </QueryClientProvider>,
  );

  return {
    queryClient,
    router,
    ...view,
  };
}

/**
 * The head tags a route leaves applied. Counts the description metas too: the
 * root and route heads are merged by name, so there must only ever be one.
 */
export function readDocumentHead() {
  const descriptions = document.head.querySelectorAll('meta[name="description"]');

  return {
    title: document.title,
    description: descriptions[0]?.getAttribute("content") ?? null,
    descriptionCount: descriptions.length,
  };
}
