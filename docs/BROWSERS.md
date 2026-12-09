# Browser Support

ft_transcendence supports the latest stable releases of three browsers:

| Browser | Engine | Tested by |
| --- | --- | --- |
| Google Chrome | Blink | Berçem |
| Mozilla Firefox | Gecko | Furkan |
| Apple Safari | WebKit | Yiğit |

Microsoft Edge uses the same engine as Chrome and is expected to behave like it, but it is not part of the tested
set.

The application uses only web standards that all three engines implement: JavaScript bundled by Vite for its default browser target,
WebSockets over TLS, `HttpOnly` and `Secure` cookies with `SameSite=Lax`, CSS custom properties, grid and flexbox,
and the Canvas API for the avatar crop. It uses no browser-specific API and no vendor-prefixed CSS of its own.

## How each browser is tested

Every flow below is run in each browser against the stack started with `make up`, with the developer console open.
A browser passes when every flow works, the console shows no JavaScript warning or error, and the screens look and
behave the same as in Chrome, at desktop width and at phone width (the browser's responsive mode).

1. Accept the local certificate, open the landing page, switch the language between English, French and Turkish.
2. Register, log out, log in again; a wrong password shows the error under the form.
3. Google sign-in, when `GOOGLE_CLIENT_ID` is configured.
4. Open the Privacy Policy, the Terms of Service and the status page from the footer.
5. Change the username; choose an avatar preset; upload, crop and save an image; delete the account at the end.
6. Search a player, send a friend request, accept it in a second browser, see the friend's online status change.
7. Create a room, join it from the other browsers with its code, take seats and roles, get ready, start a match.
8. Give a clue, guess, pass and finish the match; review the results and return to the room.
9. Close the tab during a match and reopen it: the player is back in the same seat.

The browsers are also mixed in one match (for example a Spymaster in Safari and Operatives in Chrome and
Firefox), since a real room has players on different browsers.

## Results

On 2026-12-09 the team opened and used the application in the three browsers above. No error and no difference in
layout or behavior was found.

## Browser-specific limitations

- **The local certificate is self-signed**, so each browser shows a warning the first time and must accept the
  certificate once. Firefox keeps its own certificate store: accepting it in Chrome or Safari does not carry over to
  Firefox. A private window forgets the exception when it closes. A deployment with a real certificate
  ([`DEPLOY.md`](DEPLOY.md#real-certificates)) has no warning in any browser.
- **Google sign-in** needs third-party sign-in pages to be allowed. A browser setting or extension that blocks
  `accounts.google.com` blocks Google sign-in; registration with email and password is not affected.

No other limitation is known in the supported browsers.
