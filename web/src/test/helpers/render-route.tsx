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
import { act, render } from "@testing-library/react";
import RoutePending from "@/components/app/RoutePending";
import { routeTree } from "@/routeTree.gen";
import { createTestQueryClient } from "./render";
import { trackedRouters } from "./settle-routers";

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
    defaultPendingComponent: RoutePending,
  });
  trackedRouters.add(router);

  // A second into a navigation the router shows the new page's loading view,
  // its script loaded or not. On a busy machine it may not be, and React's
  // development build reports that as an error, which fails the test.
  await Promise.all(
    Object.values(router.routesById).map((route) => route.options.pendingComponent?.preload?.()),
  );

  await act(async () => {
    await router.load();
  });

  const routerElement = (
    <RouterProvider router={router} context={{ queryClient }} />
  );

  // Awaited: a route component reads its script with use(), and React's act
  // stops there, loaded or not, until it is awaited.
  const view = await act(async () =>
    render(
      <QueryClientProvider client={queryClient}>
        {options?.wrapper ? options.wrapper(routerElement) : routerElement}
      </QueryClientProvider>,
    ),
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
