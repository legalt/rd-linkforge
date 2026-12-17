package rest

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/legalt/rd-linkforge/internal/click"
)

const (
	websocketWriteTimeout = 10 * time.Second
	websocketPongTimeout  = 60 * time.Second
	websocketPingInterval = 45 * time.Second
	websocketReadLimit    = 1024
)

var upgrader = websocket.Upgrader{}

type liveEvent struct {
	Type    string    `json:"type"`
	Code    string    `json:"code"`
	At      time.Time `json:"at"`
	Referer string    `json:"referer,omitempty"`
	Country string    `json:"country,omitempty"`
}

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.websocketOwner(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "valid bearer token required")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	events, unsubscribe := s.publisher.Subscribe(ctx, owner)
	defer unsubscribe()

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	disconnected := make(chan struct{})
	conn.SetReadLimit(websocketReadLimit)
	_ = conn.SetReadDeadline(time.Now().Add(websocketPongTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(websocketPongTimeout))
	})
	go func() {
		defer close(disconnected)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	ticker := time.NewTicker(websocketPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-disconnected:
			return
		case <-ctx.Done():
			return
		case event, open := <-events:
			if !open {
				return
			}
			if err := writeLiveEvent(conn, event); err != nil {
				return
			}
		case <-ticker.C:
			_ = conn.SetWriteDeadline(time.Now().Add(websocketWriteTimeout))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (s *Server) websocketOwner(r *http.Request) (string, bool) {
	if s.verifier == nil {
		return "", false
	}
	token := r.URL.Query().Get("token")
	if token == "" {
		fields := strings.Fields(r.Header.Get("Authorization"))
		if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
			token = fields[1]
		}
	}
	if token == "" {
		return "", false
	}
	claims, err := s.verifier.Verify(r.Context(), token)
	return claims.UserID, err == nil && claims.UserID != ""
}

func writeLiveEvent(conn *websocket.Conn, event click.Click) error {
	_ = conn.SetWriteDeadline(time.Now().Add(websocketWriteTimeout))
	return conn.WriteJSON(liveEvent{
		Type: "click", Code: event.Code, At: event.At.UTC(),
		Referer: event.Referer, Country: event.Country,
	})
}
