// Module state: requests and mutation callbacks that outlive a sign-out read
// it after their awaits.

/**
 * An in-flight mutation's callbacks would write the previous user into the
 * next one's cache, so useSessionMutation drops them once its session ended.
 * Async work outside a mutation does the same by hand.
 */
let endedSessions = 0;

// So a 401 landing meanwhile does not end the session a second time.
let endingSession: "sign-out" | "start-over" | null = null;

export type SessionStamp = { session: number };

export function sessionStamp(): SessionStamp {
  return { session: endedSessions };
}

export function sessionEndedSince(stamp: SessionStamp | undefined) {
  return isSessionEnding() || stamp?.session !== endedSessions;
}

export function beginEndingSession() {
  endingSession = "sign-out";
}

export function isSessionEnding() {
  return endingSession !== null;
}

export function isStartingOver() {
  return endingSession === "start-over";
}

export function forgetEndedSession() {
  endedSessions += 1;
  endingSession = null;
}

type Shell = { userId: number | undefined; drop: () => void };

let shell: Shell | null = null;

/**
 * An effect of the shell, which holds the music player: whose it is, and how
 * to unmount it.
 */
export function trackShellMounted(mounted: Shell) {
  shell = mounted;
  return () => {
    shell = null;
  };
}

export function isShellMounted() {
  return shell !== null;
}

/**
 * The login page's history state, which a reload keeps. It names the user whose
 * session ended, if the shell knew one: the page to return to is theirs.
 */
export function loggedOutState<T extends object>(previous: T) {
  return { ...previous, loggedOut: true, endedUserId: shell?.userId };
}

/** Also true when nobody's session ended: a link opened while signed out. */
export function mayReturn(state: object, userId: number) {
  const { endedUserId } = state as { endedUserId?: number };
  return endedUserId === undefined || endedUserId === userId;
}

/**
 * True when the browser now belongs to another user than the shell does:
 * another tab signed in. The cache, the player and its queue, and the address
 * with its position are the first user's, so all of it goes with the document,
 * and the shell without waiting for that.
 */
export function startsOverFor(userId: number | undefined) {
  if (userId === undefined || shell?.userId === undefined || shell.userId === userId) return false;
  if (isStartingOver()) return true;

  endingSession = "start-over";
  shell.drop();
  // Back can bring this document out of the browser's page cache.
  window.addEventListener("pageshow", () => window.location.reload());
  window.location.replace("/");
  return true;
}

const SIGN_IN_CHANNEL = "igloo-sign-in";

/** The other tabs share the cookie, so they belong to the new user too. */
export function announceSignIn(userId: number) {
  const channel = new BroadcastChannel(SIGN_IN_CHANNEL);
  channel.postMessage(userId);
  channel.close();
}

export function onSignInElsewhere(listener: (userId: number) => void) {
  const channel = new BroadcastChannel(SIGN_IN_CHANNEL);
  channel.onmessage = (event: MessageEvent<number>) => listener(event.data);
  return () => channel.close();
}
