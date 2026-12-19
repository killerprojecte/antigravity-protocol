package gateway

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

const (
	consoleCookieName = "agp_console"
	consoleSessionTTL = 7 * 24 * time.Hour
)

// A TLS-terminating proxy must preserve Host, including its port. Only the
// configured external origin can assert HTTPS on an HTTP connection; never
// derive it from forwarded headers or the presence of an Origin on this request.
func (s *Server) consoleOrigin(r *http.Request) string {
	https := "https://" + r.Host
	if r.TLS != nil || slices.Contains(s.cfg.CORSOrigins, https) {
		return https
	}
	return "http://" + r.Host
}

// CORS allow-listed clients may use Bearer, never the browser's cookie.
// Same-origin GETs usually lack Origin, so also check browser fetch metadata.
func consoleSameOrigin(r *http.Request, origin string) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	if origins := r.Header.Values("Origin"); len(origins) != 0 {
		return len(origins) == 1 && origins[0] == origin
	}
	if ref := r.Referer(); ref != "" {
		u, err := url.Parse(ref)
		return err == nil && u.Scheme+"://"+u.Host == origin
	}
	return true
}

func consoleToken(r *http.Request) string {
	cookie, err := r.Cookie(consoleCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (s *Server) consoleAuthorized(r *http.Request) bool {
	if s.cfg.APIKey == "" || !strings.HasPrefix(r.URL.Path, "/admin/") || r.Header.Get("Authorization") != "" {
		return false
	}
	token := consoleToken(r)
	origin := s.consoleOrigin(r)
	return token != "" && consoleSameOrigin(r, origin) && s.store.ConsoleSessionValid(s.cfg.APIKey, origin, token)
}

func (s *Server) consoleSession(w http.ResponseWriter, r *http.Request) {
	origin := s.consoleOrigin(r)
	local := s.cfg.APIKey == "" && s.authorized(r) && consoleSameOrigin(r, origin)
	status := func(authenticated bool) {
		writeJSON(w, http.StatusOK, protocol.Object{"authenticated": authenticated, "local": local})
	}
	switch r.Method {
	case http.MethodGet:
		status(local || s.consoleAuthorized(r))
		return
	case http.MethodPost, http.MethodDelete:
		if !consoleSameOrigin(r, origin) {
			writeError(w, 403, "origin_not_allowed", "Use the console from the gateway origin.", "")
			return
		}
		if r.Header.Get("X-Agp-Admin") != "1" {
			writeError(w, 403, "admin_header_required", "Send X-Agp-Admin: 1 for session changes.", "")
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST, DELETE, OPTIONS")
		writeError(w, 405, "method_not_allowed", "Unsupported session method.", "")
		return
	}

	cookie := &http.Cookie{
		Name: consoleCookieName, Path: "/admin/", HttpOnly: true, Secure: strings.HasPrefix(origin, "https://"),
		SameSite: http.SameSiteStrictMode, MaxAge: -1, Expires: time.Unix(1, 0),
	}
	if r.Method == http.MethodPost {
		if local {
			status(true)
			return
		}
		if s.cfg.APIKey == "" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || !s.authorized(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, 401, "invalid_api_key", "A valid gateway API key is required.", "")
			return
		}
		var secret [32]byte
		rand.Read(secret[:])
		cookie.Value = base64.RawURLEncoding.EncodeToString(secret[:])
		cookie.MaxAge = int(consoleSessionTTL.Seconds())
	}
	previous := consoleToken(r)
	if s.cfg.APIKey != "" && (cookie.Value != "" || previous != "") {
		expires, err := s.store.ReplaceConsoleSession(s.cfg.APIKey, origin, previous, cookie.Value, consoleSessionTTL)
		if err != nil {
			writeError(w, 500, "session_storage_error", "Could not save the console session.", "")
			return
		}
		if cookie.Value != "" {
			cookie.Expires = expires
		}
	}
	http.SetCookie(w, cookie)
	status(local || cookie.Value != "")
}
