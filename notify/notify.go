// Package notify is a shared, fire-and-forget client for the notification
// service. Any service that produces in-app events (message, user, post, …)
// uses it to announce them; the notification service owns what happens next
// (the activity feed, push, digests). Calls never block or fail the producer.
package notify

import (
	"context"
	"log"
	"net/http"
	"time"

	"connectrpc.com/connect"

	notifypb "github.com/pmapacom/proto/gen/go/pmapa/api/notify"
	"github.com/pmapacom/proto/gen/go/pmapa/api/notify/notifyconnect"
)

// Client fires events at the notification service. A nil *Client is a valid
// disabled notifier (every method is a no-op), so callers never nil-check.
type Client struct {
	c notifyconnect.NotifyServiceClient
}

// New builds a notifier for the notification service at baseURL
// (e.g. "http://notification:8080"). Empty baseURL ⇒ nil (disabled).
func New(baseURL string) *Client {
	if baseURL == "" {
		return nil
	}
	return &Client{
		c: notifyconnect.NewNotifyServiceClient(http.DefaultClient, baseURL),
	}
}

// Notify fires one in-app event for the given recipients. Fire-and-forget: it
// returns immediately, never blocks the caller, and failures are logged only —
// a lost notification must never fail the action that produced it.
func (n *Client) Notify(typ string, userIDs []string, actorID string, data map[string]string) {
	if n == nil || typ == "" || len(userIDs) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := n.c.Notify(ctx, connect.NewRequest(&notifypb.NotifyRequest{
			Type:    typ,
			UserIds: userIDs,
			ActorId: actorID,
			Data:    data,
		}))
		if err != nil {
			log.Printf("notify %s: %v", typ, err)
		}
	}()
}
