import { useLayoutEffect, useRef, type RefObject } from "react";

type Options = {
  /** Only for a target that is not a control: nobody can be using it. */
  returns?: boolean;
};

/**
 * A disabled button loses focus to the body. Runs in a layout effect on every
 * render: the DOM has `disabled`, but the browser has not moved focus yet.
 */
export function useFocusHandoff(
  scopeRef: RefObject<HTMLElement | null>,
  targetRef: RefObject<HTMLElement | null>,
  { returns = false }: Options = {},
) {
  const handedOffFromRef = useRef<HTMLButtonElement | null>(null);

  useLayoutEffect(() => {
    const scope = scopeRef.current;
    const target = targetRef.current;
    if (!scope || !target) return;

    const active = document.activeElement;

    if (
      active instanceof HTMLButtonElement &&
      active.disabled &&
      scope.contains(active)
    ) {
      handedOffFromRef.current = active;
      target.focus({ preventScroll: true });
      return;
    }

    const from = handedOffFromRef.current;
    if (!from) return;

    if (active !== target) {
      handedOffFromRef.current = null;
      return;
    }

    if (returns && from.isConnected && !from.disabled) {
      handedOffFromRef.current = null;
      from.focus({ preventScroll: true });
    }
  });
}
