package group

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

// A long initial queue can put this member late in the first round. On the
// next tick it moves to the front, while another group just refreshed B.
func TestOpenBoxURLTestCadenceDelayedMember(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &recoveryLeaf{tag: "late", dial: downRecovery}
		b := &recoveryLeaf{tag: "shared", dial: downRecovery}
		proxy := recoveryGroup(t, a, b)
		g := proxy.group
		ctx := context.Background()
		g.ctx = ctx
		g.logger = proxy.logger
		start := time.Now()
		time.Sleep(3 * time.Minute)
		seedRecovery(proxy, a.tag, g.ProbeLink())
		seedRecovery(proxy, b.tag, g.ProbeLink())
		g.checkScheduled(ctx)
		time.Sleep(time.Until(start.Add(59 * time.Minute)))
		seedRecovery(proxy, b.tag, g.ProbeLink())
		time.Sleep(time.Until(start.Add(time.Hour)))
		// An on-demand non-forced request must still share the cached checks.
		g.CheckOutbounds(ctx, false)
		if a.calls.Load() != 0 || b.calls.Load() != 0 {
			t.Fatal("ordinary check bypassed cache")
		}
		g.checkScheduled(ctx)
		if a.calls.Load() != 1 || b.calls.Load() != 0 {
			t.Fatalf("scheduled dials late=%d, recently refreshed=%d", a.calls.Load(), b.calls.Load())
		}
		g.checkScheduled(ctx)
		if a.calls.Load() != 1 || b.calls.Load() != 0 {
			t.Fatal("immediate catch-up tick caused a check storm")
		}
	})
}
