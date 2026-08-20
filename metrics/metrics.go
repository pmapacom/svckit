// Package metrics pushes service metrics to the stats service.
//
// The design is SELF-HEALING. Real-time freshness comes from fire-and-forget
// [Pusher.Inc] calls at the operation points — but an Inc can be lost (crash,
// network blip) or overcount (idempotent replay), and a bare counter would
// keep that error forever. So each service also runs [Pusher.Reconcile]: a
// loop that periodically recomputes the AUTHORITATIVE values from the
// service's own database (the source of truth) and overwrites the metrics
// with `Set`. Any drift — lost increments, double counts, ordering races —
// heals within one reconcile cycle; Inc only narrows the freshness gap
// between cycles.
package metrics

import (
	"context"
	"log"
	"net/http"
	"time"

	"connectrpc.com/connect"

	statsv1 "github.com/pmapacom/proto/gen/go/pmapa/api/stats"
	statsv1connect "github.com/pmapacom/proto/gen/go/pmapa/api/stats/statsconnect"
)

// Pusher pushes metrics to the stats service. A nil *Pusher is a valid
// disabled pusher (every method is a no-op), so callers never nil-check.
type Pusher struct {
	c statsv1connect.StatsServiceClient
}

// New builds a pusher for the stats service at baseURL
// (e.g. "http://stats:8080"). Empty baseURL ⇒ nil (disabled).
func New(baseURL string) *Pusher {
	if baseURL == "" {
		return nil
	}
	return &Pusher{
		c: statsv1connect.NewStatsServiceClient(http.DefaultClient, baseURL),
	}
}

// Inc bumps a counter fire-and-forget: it returns immediately, never blocks
// the caller's request path, and failures are only logged — Reconcile heals
// any resulting drift. delta 0 counts as 1.
func (p *Pusher) Inc(name string, delta int64) {
	if p == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := p.c.Inc(ctx, connect.NewRequest(&statsv1.IncRequest{
			Name:  name,
			Delta: delta,
		}))
		if err != nil {
			log.Printf("metrics: inc %s: %v", name, err)
		}
	}()
}

// Reconcile overwrites the metrics with their authoritative values from
// [source] now and then every [interval], until ctx is cancelled. Run it in a
// goroutine from main. A failing round is logged and retried next interval.
//
// The overwrite can race a concurrent Inc (an increment landing between the
// source's read and the Set is briefly lost) — that too heals on the next
// round; the guarantee is convergence, not instant exactness.
func (p *Pusher) Reconcile(ctx context.Context, interval time.Duration, source func(context.Context) (map[string]int64, error)) {
	if p == nil {
		return
	}
	for {
		p.reconcileOnce(ctx, source)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (p *Pusher) reconcileOnce(ctx context.Context, source func(context.Context) (map[string]int64, error)) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	values, err := source(rctx)
	if err != nil {
		log.Printf("metrics: reconcile source: %v", err)
		return
	}
	for name, v := range values {
		if _, err := p.c.Set(rctx, connect.NewRequest(&statsv1.SetRequest{
			Name:  name,
			Value: v,
		})); err != nil {
			log.Printf("metrics: reconcile set %s: %v", name, err)
			return // stats unreachable — retry the whole round next interval
		}
	}
}
