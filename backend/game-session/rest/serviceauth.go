package rest

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// ServiceAccessCheck authenticates private callers by their Bearer credential
// and authorizes them per scope.
type ServiceAccessCheck struct {
	credentials   []serviceCredential
	serviceScopes map[string][]string
}

// serviceCredential keeps only a digest of an accepted credential, so every
// comparison has the same length and runs in constant time.
type serviceCredential struct {
	digest  [sha256.Size]byte
	service string
}

// NewServiceAccessCheck accepts, per calling service, its current and possibly
// previous credential (during a rotation), and the scopes each service holds.
func NewServiceAccessCheck(serviceTokens map[string][]string, serviceScopes map[string][]string) *ServiceAccessCheck {
	check := &ServiceAccessCheck{serviceScopes: serviceScopes}
	for service, tokens := range serviceTokens {
		for _, token := range tokens {
			if token == "" {
				continue
			}
			check.credentials = append(check.credentials, serviceCredential{digest: sha256.Sum256([]byte(token)), service: service})
		}
	}
	return check
}

func (check *ServiceAccessCheck) RequireScope(scope string) gin.HandlerFunc {
	return func(c *gin.Context) {
		requestingService, found := check.findServiceByToken(c.GetHeader("Authorization"))
		if !found {
			writeError(c, http.StatusUnauthorized, "SERVICE_UNAUTHENTICATED", "Service credentials are missing or invalid.", nil)
			c.Abort()
			return
		}
		if !check.hasScope(requestingService, scope) {
			writeError(c, http.StatusForbidden, "SERVICE_FORBIDDEN", "This service is not allowed to perform this operation.", nil)
			c.Abort()
			return
		}
		c.Next()
	}
}

func (check *ServiceAccessCheck) findServiceByToken(authHeader string) (string, bool) {
	scheme, token, found := strings.Cut(authHeader, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return "", false
	}
	presented := sha256.Sum256([]byte(token))
	// Every accepted credential is compared, so the time taken does not tell
	// which one, if any, matched.
	requestingService, found := "", false
	for _, candidate := range check.credentials {
		if subtle.ConstantTimeCompare(candidate.digest[:], presented[:]) == 1 {
			requestingService, found = candidate.service, true
		}
	}
	return requestingService, found
}

func (check *ServiceAccessCheck) hasScope(requestingService, scope string) bool {
	for _, allowedScope := range check.serviceScopes[requestingService] {
		if allowedScope == scope {
			return true
		}
	}
	return false
}
