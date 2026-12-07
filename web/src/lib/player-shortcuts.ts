const SLIDER_KEYS: ReadonlySet<string> = new Set([
  "ArrowLeft",
  "ArrowRight",
  "ArrowUp",
  "ArrowDown",
  "Home",
  "End",
  "PageUp",
  "PageDown",
]);

const TEXT_ENTRY_SELECTOR = 'textarea, select, input:not([type="range"])';
const SLIDER_SELECTOR = 'input[type="range"], [role="slider"]';
const ACTIVATABLE_SELECTOR = [
  "button",
  "a[href]",
  "summary",
  '[role="button"]',
  '[role="checkbox"]',
  '[role="menuitem"]',
  '[role="option"]',
  '[role="radio"]',
  '[role="switch"]',
  '[role="tab"]',
].join(", ");

/**
 * Typing controls own every key; a slider only the keys it moves by, so Space
 * still plays after a drag; buttons own Space and Enter.
 */
export function shouldIgnorePlayerShortcut(event: KeyboardEvent): boolean {
  if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey) {
    return true;
  }

  const target = event.target;
  if (!(target instanceof HTMLElement)) return false;

  if (target.isContentEditable || target.closest(TEXT_ENTRY_SELECTOR)) {
    return true;
  }
  if (SLIDER_KEYS.has(event.key) && target.closest(SLIDER_SELECTOR)) {
    return true;
  }
  return (
    (event.key === " " || event.key === "Enter") &&
    target.closest(ACTIVATABLE_SELECTOR) !== null
  );
}
