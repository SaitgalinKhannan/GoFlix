package web

import (
	"GoFlix/internal/app/auth"
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
)

type ctxKey int

const claimsCtxKey ctxKey = iota

// JWTAuth middleware validates an `Authorization: Bearer <access-token>` header
// and stores the claims in the request context. Unauthenticated requests get 401.
func JWTAuth(svc *auth.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if svc.Open() {
				next.ServeHTTP(w, r)
				return
			}
			tokenStr, ok := auth.ExtractBearer(r)
			if !ok {
				http.Error(w, `{"error":"missing or invalid Authorization header"}`, http.StatusUnauthorized)
				return
			}
			claims, err := svc.Verify(tokenStr, auth.AccessTokenKind())
			if err != nil {
				http.Error(w, `{"error":"invalid or expired token"}`, http.StatusUnauthorized)
				return
			}
			ctx := context.WithValue(r.Context(), claimsCtxKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// CanWatch lets in everybody who may play films: devices with the player token,
// API clients and signed-in browsers.
func CanWatch(svc *auth.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !svc.CanWatch(r) {
				http.Error(w, `{"error":"sign in or pass the player token"}`, http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// OnlyHome protects a server without a password. Everybody at home may use it,
// but not the web sites they visit: those can send requests to home addresses,
// too, and could delete films without anybody noticing.
func OnlyHome(svc *auth.Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The TV app has an origin of its own, but also the key.
			if svc.Open() && !svc.HasPlayerToken(r) && (!sameOrigin(r) || !homeHost(r.Host)) {
				http.Error(w, "GoFlix без пароля открывается только из дома, например http://goflix.local", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" { // not a browser, or just opening a page
		return true
	}
	from, err := url.Parse(origin)
	return err == nil && from.Host == r.Host
}

// homeHost refuses public names. They mean a tunnel to the internet or a site
// whose name was pointed to a home address to get around sameOrigin.
func homeHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.Trim(host, "[]."))
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return true
	}
	for _, zone := range []string{".local", ".lan", ".home.arpa", ".ts.net"} {
		if strings.HasSuffix(host, zone) {
			return true
		}
	}
	return false
}

// ClaimsFromContext returns the JWT claims stored by JWTAuth, or nil.
func ClaimsFromContext(r *http.Request) *auth.Claims {
	if v, ok := r.Context().Value(claimsCtxKey).(*auth.Claims); ok {
		return v
	}
	return nil
}
