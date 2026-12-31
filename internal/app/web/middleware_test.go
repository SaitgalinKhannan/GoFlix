package web

import (
	"GoFlix/internal/app/auth"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOnlyHome(t *testing.T) {
	open := auth.NewService("", "", []byte("secret"), []byte("goflix"))
	hash, err := auth.HashPassword("p")
	if err != nil {
		t.Fatal(err)
	}
	closed := auth.NewService("u", hash, []byte("secret"), []byte("goflix"))

	for _, c := range []struct {
		name, host, origin, token string
		svc                       *auth.Service
		want                      int
	}{
		{"page by name", "goflix.local", "", "", open, 200},
		{"button on the page", "goflix.local", "http://goflix.local", "", open, 200},
		{"button, address with a port", "192.168.0.113:8081", "http://192.168.0.113:8081", "", open, 200},
		{"tailscale over https", "box.tail1.ts.net", "https://box.tail1.ts.net", "", open, 200},
		{"short name", "mahakam:8081", "", "", open, 200},
		{"IPv6", "[fd7a:115c::1]:8081", "", "", open, 200},
		{"another site", "goflix.local", "https://evil.example", "", open, 403},
		{"another site that hides itself", "goflix.local", "null", "", open, 403},
		{"another site guessing the key", "goflix.local", "null", "open", open, 403},
		{"another port of the same computer", "goflix.local", "http://goflix.local:3000", "", open, 403},
		{"a site pointed to a home address", "evil.example:8081", "http://evil.example:8081", "", open, 403},
		{"tunnel to the internet", "films.example.com", "", "", open, 403},
		{"the TV app", "192.168.0.113:8081", "file://", open.PlayerToken(), open, 200},
		{"tunnel with a password", "films.example.com", "", "", closed, 200},
	} {
		r := httptest.NewRequest(http.MethodPost, "/torrents", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.token != "" {
			r.Header.Set("X-Player-Token", c.token)
		}
		w := httptest.NewRecorder()
		OnlyHome(c.svc)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, w.Code, c.want)
		}
	}
}

// TestPassword checks that a password still closes everything.
func TestPassword(t *testing.T) {
	hash, err := auth.HashPassword("p")
	if err != nil {
		t.Fatal(err)
	}
	for want, svc := range map[int]*auth.Service{
		http.StatusOK:           auth.NewService("", "", []byte("secret"), []byte("goflix")),
		http.StatusUnauthorized: auth.NewService("u", hash, []byte("secret"), []byte("goflix")),
	} {
		for name, guard := range map[string]func(http.Handler) http.Handler{"downloads": JWTAuth(svc), "films": CanWatch(svc)} {
			w := httptest.NewRecorder()
			guard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
			if w.Code != want {
				t.Errorf("%s: got %d, want %d", name, w.Code, want)
			}
		}
	}
}
