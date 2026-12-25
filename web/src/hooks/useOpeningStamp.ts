import { useEffect, useRef } from "react";

/**
 * For a dialog or menu that a request closes when it is answered. Closing lets
 * go of the request, so a late answer leaves a later opening alone.
 *
 * Call the result before the request; what it returns says afterwards whether
 * the same opening is still up. `opening` names it where the component outlives
 * a close.
 */
export function useOpeningStamp(opening?: string | boolean) {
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
