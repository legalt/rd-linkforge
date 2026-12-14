package rest

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/legalt/rd-linkforge/internal/click"
)

func statsWindow(q url.Values, now time.Time) (click.Window, error) {
	to := now.UTC()
	var err error
	if q.Has("to") {
		to, err = time.Parse(time.RFC3339, q.Get("to"))
		if err != nil {
			return click.Window{}, fmt.Errorf("invalid to: %w", err)
		}
	}
	from := to.Add(-24 * time.Hour)
	if q.Has("from") {
		from, err = time.Parse(time.RFC3339, q.Get("from"))
		if err != nil {
			return click.Window{}, fmt.Errorf("invalid from: %w", err)
		}
	}
	if !from.Before(to) {
		return click.Window{}, errors.New("from must precede to")
	}
	return click.Window{From: from.UTC(), To: to.UTC()}, nil
}

func (s *Server) series(w http.ResponseWriter, r *http.Request, owner string) {
	l, err := s.ownedLink(r.Context(), owner, r.PathValue("code"))
	if err != nil {
		s.respondError(w, err)
		return
	}
	q := r.URL.Query()
	window, err := statsWindow(q, s.now())
	if err != nil {
		validationError(w, err.Error())
		return
	}
	gran := click.GranularityHour
	if q.Has("granularity") {
		gran = click.Granularity(q.Get("granularity"))
	}
	if gran != click.GranularityHour && gran != click.GranularityDay {
		validationError(w, "granularity must be hour or day")
		return
	}
	buckets, err := s.aggregator.Series(r.Context(), l.Code, window, gran)
	if err != nil {
		s.respondError(w, err)
		return
	}
	type bucket struct {
		Start  time.Time `json:"start"`
		Clicks int64     `json:"clicks"`
	}
	result := make([]bucket, 0, len(buckets))
	for _, b := range buckets {
		result = append(result, bucket{Start: b.Start.UTC(), Clicks: b.Clicks})
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": l.Code, "granularity": gran, "buckets": result})
}

func (s *Server) top(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	window, err := statsWindow(q, s.now())
	if err != nil {
		validationError(w, err.Error())
		return
	}
	n := 10
	if q.Has("n") {
		n, err = strconv.Atoi(q.Get("n"))
		if err != nil || n < 1 || n > 100 {
			validationError(w, "n must be an integer from 1 to 100")
			return
		}
	}
	totals, err := s.aggregator.Top(r.Context(), window, n)
	if err != nil {
		s.respondError(w, err)
		return
	}
	type item struct {
		Code   string `json:"code"`
		Clicks int64  `json:"clicks"`
	}
	items := make([]item, 0, len(totals))
	for _, t := range totals {
		items = append(items, item{Code: t.Code, Clicks: t.Clicks})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
