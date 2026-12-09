/** Route paths, single source for links and guards. Profile is a modal, not a route. */
export const ROUTES = {
  landing: '/',
  login: '/login',
  register: '/register',
  lobby: '/lobby',
  room: '/room/:roomId',
  privacy: '/privacy',
  terms: '/terms',
} as const;

/**
 * The status page. It is served by the Status Service through the ingress, not by
 * the React router, so it is a plain link that leaves the app; `lang` keeps the
 * page in the language the user chose.
 */
export const statusPagePath = (language: string): string =>
  `/status?lang=${encodeURIComponent(language)}`;

export const roomPath = (roomId: number | string): string => `/room/${roomId}`;
