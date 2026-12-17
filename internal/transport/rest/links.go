package rest

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/legalt/rd-linkforge/internal/base62"
	"github.com/legalt/rd-linkforge/internal/click"
	"github.com/legalt/rd-linkforge/internal/link"
)

type linkResponse struct {
	Code      string    `json:"code"`
	Target    string    `json:"target"`
	OwnerID   string    `json:"owner_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

func describeLink(l link.Link) linkResponse {
	return linkResponse{Code: l.Code, Target: l.Target, OwnerID: l.OwnerID, CreatedAt: l.CreatedAt.UTC(), ExpiresAt: l.ExpiresAt.UTC()}
}

type createRequest struct {
	Target    string     `json:"target"`
	Alias     string     `json:"alias"`
	ExpiresAt *time.Time `json:"expires_at"`
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request, owner string) {
	body, ok := readObject[createRequest](w, r)
	if !ok {
		return
	}
	req := link.ShortenRequest{Target: body.Target, Alias: body.Alias, OwnerID: owner}
	if body.ExpiresAt != nil {
		if body.ExpiresAt.IsZero() {
			s.respondError(w, link.ErrInvalidExpiry)
			return
		}
		req.ExpiresAt = body.ExpiresAt.UTC()
	}
	l, err := s.links.Shorten(r.Context(), req)
	if err != nil {
		s.respondError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/links/"+l.Code)
	writeJSON(w, http.StatusCreated, describeLink(l))
}

func (s *Server) listLinks(w http.ResponseWriter, r *http.Request, owner string) {
	q := r.URL.Query()
	page := link.Page{Cursor: q.Get("cursor")}
	if q.Has("limit") {
		limit, err := strconv.Atoi(q.Get("limit"))
		if err != nil {
			validationError(w, "limit must be an integer")
			return
		}
		page.Limit = limit
	}
	page = page.Normalize()
	links, err := s.links.List(r.Context(), owner, page)
	if err != nil {
		s.respondError(w, err)
		return
	}
	result := struct {
		Items      []linkResponse `json:"items"`
		NextCursor string         `json:"next_cursor,omitempty"`
	}{Items: make([]linkResponse, 0, len(links))}
	for _, l := range links {
		result.Items = append(result.Items, describeLink(l))
	}
	if len(links) == page.Limit {
		result.NextCursor = base62.Encode(links[len(links)-1].ID)
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) ownedLink(ctx context.Context, owner, code string) (link.Link, error) {
	l, err := s.links.Resolve(ctx, code)
	if err != nil {
		return link.Link{}, err
	}
	if l.OwnerID != owner {
		return link.Link{}, link.ErrForbidden
	}
	return l, nil
}

func (s *Server) getLink(w http.ResponseWriter, r *http.Request, owner string) {
	l, err := s.ownedLink(r.Context(), owner, r.PathValue("code"))
	if err != nil {
		s.respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, describeLink(l))
}

func (s *Server) deleteLink(w http.ResponseWriter, r *http.Request, owner string) {
	if err := s.links.Delete(r.Context(), owner, r.PathValue("code")); err != nil {
		s.respondError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) redirect(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	l, err := s.links.Resolve(r.Context(), code)
	if err != nil {
		s.respondError(w, err)
		return
	}
	event := click.Click{
		Code: code, At: s.now().UTC(),
		Referer: r.Referer(), UserAgent: r.UserAgent(),
		IPHash: hashIP(s.ipKey, r.RemoteAddr), OwnerID: l.OwnerID,
	}
	if s.ingester.Submit(event) {
		s.publisher.Publish(event)
	}
	w.Header().Set("Cache-Control", "private, max-age=0")
	http.Redirect(w, r, l.Target, http.StatusFound)
}
