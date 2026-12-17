package rest

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/legalt/rd-linkforge/internal/auth"
	"github.com/legalt/rd-linkforge/internal/link"
)

//go:embed openapi.yaml
var openAPI []byte

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", s.readiness)
	mux.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(openAPI)
	})
	mux.HandleFunc("GET /ws/live", s.live)
	if s.metricsHandler != nil {
		mux.Handle("GET /metrics", s.metricsHandler)
	}

	if s.accounts != nil {
		mux.HandleFunc("POST /api/v1/auth/register", s.register)
		mux.HandleFunc("POST /api/v1/auth/login", s.login)
	}
	mux.HandleFunc("POST /api/v1/links", s.authorize(s.createLink))
	mux.HandleFunc("GET /api/v1/links", s.authorize(s.listLinks))
	mux.HandleFunc("GET /api/v1/links/{code}", s.authorize(s.getLink))
	mux.HandleFunc("DELETE /api/v1/links/{code}", s.authorize(s.deleteLink))
	mux.HandleFunc("GET /api/v1/links/{code}/stats", s.authorize(s.series))
	mux.HandleFunc("GET /api/v1/stats/top", s.authorize(s.top))
	mux.HandleFunc("GET /{code}", s.redirect)
	mux.HandleFunc("/", notFound)
	// Unknown routes return JSON, not ServeMux's implicit HEAD or path redirects.
	return s.instrument(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || path.Clean(r.URL.EscapedPath()) != r.URL.EscapedPath() {
			notFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "not found")
}

func (s *Server) authorize(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		fields := strings.Fields(r.Header.Get("Authorization"))
		if s.verifier != nil && len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
			claims, err := s.verifier.Verify(r.Context(), fields[1])
			if err == nil && claims.UserID != "" {
				next(w, r, claims.UserID)
				return
			}
		}
		writeError(w, http.StatusUnauthorized, "unauthorized", "valid bearer token required")
	}
}

func (s *Server) readiness(w http.ResponseWriter, r *http.Request) {
	if s.ready != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.ready(ctx); err != nil {
			s.logger.Error("readiness check", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func validationError(w http.ResponseWriter, message string) {
	writeError(w, http.StatusBadRequest, "validation_failed", message)
}

func (s *Server) respondError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid email or password")
	case errors.Is(err, link.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "link not found")
	case errors.Is(err, link.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "link belongs to another user")
	case errors.Is(err, link.ErrAliasTaken):
		writeError(w, http.StatusConflict, "alias_taken", "alias already taken")
	case errors.Is(err, auth.ErrEmailTaken):
		writeError(w, http.StatusConflict, "email_taken", "email already taken")
	case errors.Is(err, link.ErrExpired):
		writeError(w, http.StatusGone, "expired", "link expired")
	case errors.Is(err, link.ErrEmptyTarget), errors.Is(err, link.ErrUnsupportedScheme), errors.Is(err, link.ErrInvalidAlias),
		errors.Is(err, link.ErrReservedAlias), errors.Is(err, link.ErrInvalidExpiry), errors.Is(err, link.ErrInvalidCursor), errors.Is(err, link.ErrEmptyOwner),
		errors.Is(err, auth.ErrInvalidEmail), errors.Is(err, auth.ErrInvalidPassword):
		validationError(w, "invalid request parameters")
	default:
		s.logger.Error("request failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// The JSON decoder accepts null for a struct. Only an object is valid here.
func readObject[T any](w http.ResponseWriter, r *http.Request) (*T, bool) {
	var body *T
	if !readJSON(w, r, &body) {
		return nil, false
	}
	if body == nil {
		validationError(w, "the body must be a JSON object")
		return nil, false
	}
	return body, true
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	c, ok := readObject[auth.Credentials](w, r)
	if !ok {
		return
	}
	u, err := s.accounts.Register(r.Context(), *c)
	if err != nil {
		s.respondError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": u.ID, "email": u.Email, "created_at": u.CreatedAt.UTC()})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	c, ok := readObject[auth.Credentials](w, r)
	if !ok {
		return
	}
	tok, err := s.accounts.Login(r.Context(), *c)
	if err != nil {
		s.respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"access_token": tok.Value, "expires_in": int64(tok.ExpiresAt.Sub(s.now()) / time.Second)})
}
