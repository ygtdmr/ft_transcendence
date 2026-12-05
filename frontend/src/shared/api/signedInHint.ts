/**
 * The `ft_signed_in` hint Auth sets beside the session cookies and clears with them.
 *
 * It holds no credential, only `1`, and is the one session cookie a script can read. The
 * app checks it before bootstrapping: a visitor without it is signed out, so the app does
 * not ask for a session it would be refused, whose `401`s the browser logs as console
 * errors. A hint that outlived its session (revoked elsewhere, or expired) costs one
 * bootstrap ending in `SESSION_EXPIRED`, after which the app deletes it here.
 */
const SIGNED_IN_HINT = 'ft_signed_in';

const ATTRIBUTES = 'Path=/; Secure; SameSite=Lax';

export function hasSignedInHint(): boolean {
  return document.cookie.split('; ').some((pair) => pair === `${SIGNED_IN_HINT}=1`);
}

export function clearSignedInHint(): void {
  document.cookie = `${SIGNED_IN_HINT}=; Max-Age=0; ${ATTRIBUTES}`;
}

/** Only the mock REST layer sets the hint; against the real backend, Auth does. */
export function setSignedInHint(): void {
  document.cookie = `${SIGNED_IN_HINT}=1; ${ATTRIBUTES}`;
}
