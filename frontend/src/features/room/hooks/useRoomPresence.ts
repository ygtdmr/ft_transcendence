/**
 * Global online state of the room's members, from `GET /api/v2/rooms/{room_id}/presence`.
 *
 * The room snapshot and room events carry no presence, so it is read over REST: when the room
 * view opens, after the room socket reconnects, and every `REFRESH_MS`. A membership change does
 * not trigger a read; a member with no value yet is `UNKNOWN` until the next answer. A failed
 * read (`503` when any member's state is unknown, or no answer at all) makes every member
 * `UNKNOWN` and is retried at the next refresh.
 *
 * `ONLINE` is global: any open room or notification socket counts. It says nothing about the
 * member's room connection and grants no room right.
 */

import { useCallback, useEffect, useRef, useState } from 'react';

import { useConnectionStore } from '@shared/stores';

import { getRoomPresence } from '../api';

export type MemberPresence = 'ONLINE' | 'OFFLINE' | 'UNKNOWN';

/** How often an open room view reads presence again. */
const REFRESH_MS = 30_000;

export function useRoomPresence(roomId: number): (userId: number) => MemberPresence {
  const [known, setKnown] = useState<ReadonlyMap<number, boolean>>(() => new Map());
  const mounted = useRef(true);

  const load = useCallback(async () => {
    try {
      const { members } = await getRoomPresence(roomId);
      if (!mounted.current) return;
      setKnown(new Map(members.map((member) => [member.user_id, member.is_online])));
    } catch {
      if (mounted.current) setKnown(new Map());
    }
  }, [roomId]);

  useEffect(() => {
    mounted.current = true;
    void load();
    const timer = setInterval(() => void load(), REFRESH_MS);
    return () => {
      mounted.current = false;
      clearInterval(timer);
    };
  }, [load]);

  useEffect(
    () =>
      useConnectionStore.subscribe((state, previous) => {
        if (state.room.status === 'OPEN' && previous.room.status !== 'OPEN') void load();
      }),
    [load],
  );

  return useCallback(
    (userId: number) => {
      const online = known.get(userId);
      if (online === undefined) return 'UNKNOWN';
      return online ? 'ONLINE' : 'OFFLINE';
    },
    [known],
  );
}
