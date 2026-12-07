/**
 * The `ft_signed_in` hint Auth sets beside the session cookies and clears with them.
 *
 * It holds no credential, only the `ft_session` expiry in Unix seconds, and is the one
 * session cookie a script can read. The app checks it before bootstrapping: a visitor
 * without it is signed out, so the app does not ask for a session it would be refused,
 * whose `401`s the browser logs as console errors. Its expiry lets the app refresh before
 * the access credential ends, and lets one tab see that another has already refreshed.
 * A hint that outlived its session (revoked elsewhere, or expired) costs one bootstrap
 * ending in `SESSION_EXPIRED`, after which the app deletes it here.
 */
const SIGNED_IN_HINT = 'ft_signed_in';

const ATTRIBUTES = 'Path=/; Secure; SameSite=Lax';

/**
 * When `ft_session` ends, in epoch milliseconds, or `null` without a hint. A value that is
 * not a number (an older hint) reads as already expired, which costs one refresh.
 */
export function signedInHintExpiry(): number | null {
  const prefix = `${SIGNED_IN_HINT}=`;
  const pair = document.cookie.split('; ').find((entry) => entry.startsWith(prefix));
  if (pair === undefined) return null;
  const seconds = Number(pair.slice(prefix.length));
  return Number.isFinite(seconds) && seconds > 0 ? seconds * 1000 : 0;
}

export function hasSignedInHint(): boolean {
  return signedInHintExpiry() !== null;
}

export function clearSignedInHint(): void {
  document.cookie = `${SIGNED_IN_HINT}=; Max-Age=0; ${ATTRIBUTES}`;
}

/** Only the mock REST layer sets the hint; against the real backend, Auth does. */
export function setSignedInHint(accessExpiresAt: string): void {
  const seconds = Math.floor(new Date(accessExpiresAt).getTime() / 1000);
  document.cookie = `${SIGNED_IN_HINT}=${seconds}; ${ATTRIBUTES}`;
}
