package controller

import (
	"net/http"
	"strconv"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/auth-service/internal/security"
)

// signedInCookie tells the SPA that a session may exist, so a signed-out visitor
// skips the session read and refresh whose 401 the browser would log. Its value is
// the ft_session expiry in Unix seconds, so the SPA refreshes before the access
// credential ends rather than after a 401. It holds no credential and nothing
// reads it here, so it is the one cookie scripts can see.
const signedInCookie = "ft_signed_in"

func setCredentials(writer http.ResponseWriter, credentials security.Credentials) {
	setCredentialCookie(writer, "ft_session", credentials.AccessToken, "/", credentials.AccessExpiresAt)
	setCredentialCookie(writer, "ft_refresh", credentials.RefreshToken, "/api/v1/auth/refresh", credentials.Refresh.ExpiresAt)
	http.SetCookie(writer, &http.Cookie{
		Name: signedInCookie, Value: strconv.FormatInt(credentials.AccessExpiresAt.Unix(), 10), Path: "/", Expires: credentials.Refresh.ExpiresAt,
		Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func clearCredentials(writer http.ResponseWriter) {
	clearCredentialCookie(writer, "ft_session", "/")
	clearCredentialCookie(writer, "ft_refresh", "/api/v1/auth/refresh")
	http.SetCookie(writer, &http.Cookie{
		Name: signedInCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0).UTC(),
		Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func clearCredentialCookie(writer http.ResponseWriter, name, path string) {
	http.SetCookie(writer, &http.Cookie{
		Name: name, Value: "", Path: path, MaxAge: -1, Expires: time.Unix(1, 0).UTC(),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}
