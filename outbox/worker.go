// Package outbox delivers committed events to the notification service.
package outbox

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	notifypb "github.com/pmapacom/proto/gen/go/pmapa/api/notify"
	"github.com/pmapacom/proto/gen/go/pmapa/api/notify/notifyconnect"
)

// Event has a stable ID across delivery attempts.
type Event struct {
	ID, Type, RecipientID, ActorID string
	Data                           map[string]string
	Attempts                       int
}

// Store leases and acknowledges events in the owning service's database.
type Store interface {
	ClaimEvent(context.Context) (Event, bool, error)
	FinishEvent(context.Context, Event, bool) error
}

// Run retries until cancellation. A crash after delivery is safe because the
// notification service deduplicates using the stable outbox ID.
func Run(ctx context.Context, db Store, url string) {
	client := notifyconnect.NewNotifyServiceClient(&http.Client{Timeout: 5 * time.Second}, url)
	for ctx.Err() == nil {
		event, found, err := db.ClaimEvent(ctx)
		if err != nil {
			slog.Error("claim notification event", "err", err)
		} else if found {
			data := make(map[string]string, len(event.Data)+1)
			for k, v := range event.Data {
				data[k] = v
			}
			data["_outbox_id"] = event.ID
			call, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, sendErr := client.Notify(call, connect.NewRequest(&notifypb.NotifyRequest{
				Type: event.Type, UserIds: []string{event.RecipientID}, ActorId: event.ActorID, Data: data,
			}))
			cancel()
			if sendErr != nil {
				slog.Warn("deliver notification event", "id", event.ID, "err", sendErr)
			}
			if err := db.FinishEvent(ctx, event, sendErr == nil); err != nil {
				slog.Error("finish notification event", "id", event.ID, "err", err)
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
