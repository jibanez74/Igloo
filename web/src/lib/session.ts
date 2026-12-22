// Module state: requests and mutation callbacks that outlive a sign-out read
// it after their awaits.

/**
 * An in-flight mutation's callbacks would write the previous user into the
 * next one's cache, so useSessionMutation drops them once its session ended.
 * Async work outside a mutation does the same by hand.
 */
let endedSessions = 0;

// So a 401 landing meanwhile does not end the session a second time.
let endingSession = false;

export type SessionStamp = { session: number };

export function sessionStamp(): SessionStamp {
  return { session: endedSessions };
}

export function sessionEndedSince(stamp: SessionStamp | undefined) {
  return endingSession || stamp?.session !== endedSessions;
}

export function beginEndingSession() {
  endingSession = true;
}

export function isSessionEnding() {
  return endingSession;
}

export function forgetEndedSession() {
  endedSessions += 1;
  endingSession = false;
}

let shellMounted = false;

/** An effect of the shell, which holds the music player. */
export function trackShellMounted() {
  shellMounted = true;
  return () => {
    shellMounted = false;
  };
}

export function isShellMounted() {
  return shellMounted;
}
