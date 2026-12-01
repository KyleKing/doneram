package resolver

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// DefaultCooldown is how long a release must have existed before doneram
// offers it, matching Dependabot's own three-day default. It is the window
// in which a compromised or broken release is usually pulled.
const DefaultCooldown = 72 * time.Hour

type cooldownKey struct{}

// ContextWithCooldown carries the minimum release age for every resolver on
// this run. Zero offers a release the moment it appears.
func ContextWithCooldown(ctx context.Context, d time.Duration) context.Context {
	ctx = context.WithValue(ctx, holdsKey{}, &holds{byName: map[string]string{}})
	return context.WithValue(ctx, cooldownKey{}, d)
}

type holdsKey struct{}

type holds struct {
	mu     sync.Mutex
	byName map[string]string
}

// noteHold records the newest release the cooldown withheld, so a report
// can say a pin is "up to date" only until that release ages in.
func noteHold(ctx context.Context, name, version string, published time.Time) {
	h, ok := ctx.Value(holdsKey{}).(*holds)
	if !ok {
		return
	}
	d, _ := ctx.Value(cooldownKey{}).(time.Duration)
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, seen := h.byName[name]; !seen {
		h.byName[name] = fmt.Sprintf("%s is offered from %s", version, published.Add(d).UTC().Format("2006-01-02 15:04 MST"))
	}
}

// HeldFor says which release the cooldown withheld for name, or "" when it
// held none.
func HeldFor(ctx context.Context, name string) string {
	h, ok := ctx.Value(holdsKey{}).(*holds)
	if !ok {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.byName[name]
}

// cooldownCutoff is the newest publication time a release may carry and
// still be offered, or the zero time when nothing is held back.
func cooldownCutoff(ctx context.Context) time.Time {
	d, ok := ctx.Value(cooldownKey{}).(time.Duration)
	if !ok || d <= 0 {
		return time.Time{}
	}
	return time.Now().Add(-d)
}
