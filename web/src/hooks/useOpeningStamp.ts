import { useEffect, useRef } from "react";

/**
 * For a dialog or menu that a request closes when it is answered. Closing lets
 * go of the request, so a late answer leaves a later opening alone.
 *
 * Call the result before the request; what it returns says afterwards whether
 * the same opening is still up. `opening` is the owner's open state, or what is
 * open: content stays mounted while it fades out, and a tab can unmount early.
 */
export function useOpeningStamp(opening: unknown) {
  const openingRef = useRef<object>({});
  useEffect(
    () => () => {
      openingRef.current = {};
    },
    [opening],
  );

  return () => {
    const stamped = openingRef.current;
    return () => openingRef.current === stamped;
  };
}
