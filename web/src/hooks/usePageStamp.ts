import { useRouter } from "@tanstack/react-router";

/**
 * For a request that leaves the page once it is answered, such as deleting
 * what the page shows. Back still works meanwhile, and a late answer must not
 * take a reader who has moved on away from where they are now.
 *
 * Call the result before the request; what it returns says afterwards whether
 * the reader is still on that page.
 */
export function usePageStamp() {
  const router = useRouter();

  return () => {
    const { pathname } = router.state.location;
    return () => router.state.location.pathname === pathname;
  };
}
