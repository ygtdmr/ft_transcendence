import { useCallback, useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';

import { endSignedInState } from '@app/session/endSignedInState';
import { fetchSession, refreshSession } from '@features/auth/api';
import { useSessionKeepAlive } from '@app/session/useSessionKeepAlive';
import {
  ApiError,
  accessCredentialSpent,
  clearSignedInHint,
  hasSignedInHint,
  refreshSessionOnce,
  setRefreshHandler,
} from '@shared/api';
import { useSessionStore } from '@shared/stores';
import { ErrorState, LoadingState } from '@shared/ui';

/**
 * Session bootstrap gate.
 *
 * Two jobs, both application-level rather than feature-level:
 *   1. install the silent-refresh handler on the shared REST client, so any `401`
 *      retries once after `POST /api/v1/auth/refresh` instead of logging the user out;
 *   2. read `GET /api/v1/auth/session` once before the router renders, so guards never
 *      redirect on a session that is only still `UNKNOWN`.
 *
 * Without the `ft_signed_in` hint the visitor is signed out, and the read is skipped: the
 * `401`s of the read and its refresh would only be console errors. When the hint says the
 * access credential has ended, the refresh runs before the read instead of after its `401`,
 * and while the user stays signed in `useSessionKeepAlive` renews it before it ends.
 *
 * A refresh answered `401 SESSION_EXPIRED` while the user is signed in ends the
 * signed-in state as expired: private state is cleared and the route guard sends the user
 * to Log In, which explains why. During bootstrap the same failure is simply the anonymous
 * state, since there was no session to lose.
 *
 * Only a refused credential is the anonymous state. When the read or its refresh fails
 * otherwise (`503 SERVICE_UNAVAILABLE`, the network), the session is still unknown: the
 * app shows that the server could not be reached and offers Try again, rather than
 * treating the visitor as signed out.
 *
 * `active_room_id` from that response is the authoritative route-recovery input — the
 * screen after a refresh is derived from server membership, never from the reloaded URL
 * (`RoomRouteGuard`, `LobbyRouteGuard`). It is paired with `active_room_api_version`: this
 * client restores only a Game v2 room, and explains a room it cannot open.
 */
export function SessionBootstrap({ children }: { children: ReactNode }) {
  const { t } = useTranslation();
  const status = useSessionStore((state) => state.status);
  const [unreachable, setUnreachable] = useState(false);
  /** The last refresh failed without `SESSION_EXPIRED`: the session may still be valid. */
  const refreshFailedTransiently = useRef(false);
  const cancelled = useRef(false);
  useSessionKeepAlive(status === 'AUTHENTICATED');

  const readSession = useCallback(async () => {
    setUnreachable(false);
    refreshFailedTransiently.current = false;
    // A refresh that ended the session has already settled it as anonymous.
    if (accessCredentialSpent() && !(await refreshSessionOnce())) {
      if (!cancelled.current && refreshFailedTransiently.current) setUnreachable(true);
      return;
    }
    try {
      const session = await fetchSession();
      if (!cancelled.current) useSessionStore.getState().setSession(session);
    } catch (error) {
      if (cancelled.current || !(error instanceof ApiError)) return;
      // A 401 whose refresh was refused means "no usable session": the anonymous state.
      if (error.status === 401 && !refreshFailedTransiently.current) {
        useSessionStore.getState().setAnonymous();
      } else {
        setUnreachable(true);
      }
    }
  }, []);

  useEffect(() => {
    cancelled.current = false;

    setRefreshHandler(async () => {
      try {
        await refreshSession();
        refreshFailedTransiently.current = false;
        return true;
      } catch (error) {
        // SESSION_EXPIRED: the refresh credential itself is dead — log in again. The hint
        // outlived it, so the next visit skips the bootstrap read.
        // Any other failure (the network, a 5xx) is not the end of the session: the request
        // that needed the refresh reports its own error.
        const expired = error instanceof ApiError && error.code === 'SESSION_EXPIRED';
        refreshFailedTransiently.current = !expired;
        if (expired) {
          clearSignedInHint();
          if (useSessionStore.getState().status !== 'AUTHENTICATED') {
            useSessionStore.getState().setAnonymous();
          } else endSignedInState('EXPIRED');
        }
        return false;
      }
    });

    if (!hasSignedInHint()) {
      useSessionStore.getState().setAnonymous();
    } else {
      void readSession();
    }

    return () => {
      cancelled.current = true;
      setRefreshHandler(null);
    };
  }, [readSession]);

  if (status === 'UNKNOWN') {
    return unreachable ? (
      <main className="flex min-h-screen items-center justify-center">
        <ErrorState
          title={t('auth.feedback.unavailableTitle')}
          description={t('auth.feedback.unavailableBody')}
          onRetry={() => void readSession()}
          retryLabel={t('common.retry')}
        />
      </main>
    ) : (
      <LoadingState label={t('common.loading')} className="min-h-screen" />
    );
  }

  return <>{children}</>;
}
