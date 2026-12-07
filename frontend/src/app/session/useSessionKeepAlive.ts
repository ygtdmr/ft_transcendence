import { useEffect } from 'react';

import { accessCredentialSpent, refreshSessionOnce, signedInHintExpiry } from '@shared/api';

/** How long before the access credential ends the refresh runs. */
const LEAD_MS = 60_000;

/** After a refresh that failed without ending the session (the network), try again. */
const RETRY_MS = 30_000;

/** Timers in a background tab can sleep longer; a check this often catches up. */
const MAX_WAIT_MS = 5 * 60_000;

/**
 * Renews the access credential shortly before it ends, while the user is signed in.
 *
 * Without it, the first request after the expiry would fail with `401` before the silent
 * refresh, and the browser logs that failure as a console error; a room socket that
 * reconnects with an ended credential is refused the same way. The expiry comes from the
 * `ft_signed_in` hint, which every refresh rewrites, so a refresh made by another tab
 * moves this tab's next one too. A tab coming back into view checks at once, since its
 * timers may have slept.
 */
export function useSessionKeepAlive(signedIn: boolean): void {
  useEffect(() => {
    if (!signedIn) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let stopped = false;

    const schedule = (wait?: number) => {
      clearTimeout(timer);
      const expiry = signedInHintExpiry();
      if (stopped || expiry === null) return;
      const next = wait ?? Math.min(Math.max(expiry - LEAD_MS - Date.now(), 0), MAX_WAIT_MS);
      timer = setTimeout(() => void check(), next);
    };

    const check = async () => {
      clearTimeout(timer);
      // A refresh answered SESSION_EXPIRED ends the session, and with it this effect.
      if (accessCredentialSpent() && !(await refreshSessionOnce())) schedule(RETRY_MS);
      else schedule();
    };

    const onVisible = () => {
      if (document.visibilityState === 'visible') void check();
    };

    schedule();
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      stopped = true;
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [signedIn]);
}
