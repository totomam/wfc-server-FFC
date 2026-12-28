package replayvideo

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Gate limits the downloads that run at the same time, all together and for one address.
type Gate struct {
	mu  sync.Mutex
	all int
	per map[string]int
}

// Enter reports whether one more may start; then leave has to be called once.
func (g *Gate) Enter(addr string, all, each int) (leave func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.all >= all || g.per[addr] >= each {
		return nil, false
	}
	if g.per == nil {
		g.per = map[string]int{}
	}
	g.all++
	g.per[addr]++
	return sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.all--
		if g.per[addr]--; g.per[addr] <= 0 {
			delete(g.per, addr)
		}
	}), true
}

// Pace spreads the bytes of all downloads: at most Rate per second together, with a second's worth at once.
type Pace struct {
	mu   sync.Mutex
	next time.Time
}

func (p *Pace) wait(ctx context.Context, n int, rate int64) error {
	if rate <= 0 {
		return nil
	}
	p.mu.Lock()
	now := time.Now()
	if floor := now.Add(-time.Second); p.next.Before(floor) {
		p.next = floor
	}
	p.next = p.next.Add(time.Duration(int64(n) * int64(time.Second) / rate))
	d := p.next.Sub(now)
	p.mu.Unlock()
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// writeStep: a client that takes no data for this long is let go (a paused player asks again for the rest).
const writeStep = 30 * time.Second

// Writer sends a video at the common pace. It hides ReadFrom on purpose, so every byte passes Write.
type Writer struct {
	http.ResponseWriter
	Ctx  context.Context
	Pace *Pace
	Rate func() int64 // bytes per second
}

func (w Writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w Writer) Write(b []byte) (int, error) {
	if err := w.Pace.wait(w.Ctx, len(b), w.Rate()); err != nil {
		return 0, err
	}
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(writeStep))
	return w.ResponseWriter.Write(b)
}
