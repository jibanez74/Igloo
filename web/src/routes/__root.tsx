import {
  HeadContent,
  Outlet,
  createRootRouteWithContext,
} from "@tanstack/react-router";
import type { QueryClient } from "@tanstack/react-query";
import { APP_DESCRIPTION, APP_NAME } from "@/lib/constants";

type RouterContextType = {
  queryClient: QueryClient;
};

// HeadContent keeps the deepest title and one meta per name, so children
// override these. The robots noindex is static in index.html for non-JS
// crawlers.
const ROOT_HEAD = {
  meta: [
    { title: APP_NAME },
    { name: "description", content: APP_DESCRIPTION },
  ],
};

export const Route = createRootRouteWithContext<RouterContextType>()({
  head: () => ROOT_HEAD,
  component: RootLayout,
});

function RootLayout() {
  return (
    <div className="min-h-svh bg-card text-foreground antialiased">
      <HeadContent />
      <Outlet />
    </div>
  );
}
