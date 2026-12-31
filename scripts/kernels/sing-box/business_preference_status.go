package group

import (
	"slices"
	"time"

	"github.com/sagernet/sing-box/adapter"
	N "github.com/sagernet/sing/common/network"
)

const BusinessPreferenceWindowMinutes = 60

type BusinessPreferenceHit struct {
	At     int64          `json:"at"`
	Reason businessChoice `json:"reason"`
	From   string         `json:"from"`
	To     string         `json:"to"`
}

type BusinessPreferenceStatus struct {
	HasBackup   bool                   `json:"hasBackup"`
	Ready       bool                   `json:"ready"`
	Reliability uint64                 `json:"reliability"`
	Performance uint64                 `json:"performance"`
	Last        *BusinessPreferenceHit `json:"last,omitempty"`
}

type businessMinute struct {
	minute      int64
	reliability uint64
	performance uint64
}

type businessStats struct {
	minutes [BusinessPreferenceWindowMinutes]businessMinute
	last    BusinessPreferenceHit
}

// Called with p.mu held. Readiness only describes evidence seen during selection.
func (p *businessPreference) noteEvidence(until time.Time) {
	if until.After(p.evidenceUntil) {
		p.evidenceUntil = until
	}
}

func (p *businessPreference) recordHit(at time.Time, reason businessChoice, from, to string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stats == nil {
		p.stats = &businessStats{}
	}
	minute := at.Unix() / 60
	bucket := &p.stats.minutes[minute%BusinessPreferenceWindowMinutes]
	if bucket.minute > minute {
		return
	}
	if bucket.minute != minute {
		*bucket = businessMinute{minute: minute}
	}
	if reason == businessReliability {
		bucket.reliability++
	} else {
		bucket.performance++
	}
	if at.UnixMilli() >= p.stats.last.At {
		p.stats.last = BusinessPreferenceHit{at.UnixMilli(), reason, from, to}
	}
}

func (p *businessPreference) snapshot(now time.Time) *BusinessPreferenceStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	status := &BusinessPreferenceStatus{Ready: now.Before(p.evidenceUntil)}
	if p.stats != nil {
		minute := now.Unix() / 60
		first := minute - BusinessPreferenceWindowMinutes + 1
		for _, bucket := range p.stats.minutes {
			if bucket.minute >= first && bucket.minute <= minute {
				status.Reliability += bucket.reliability
				status.Performance += bucket.performance
			}
		}
		if last := p.stats.last; last.At >= first*60_000 && last.At <= now.UnixMilli() {
			status.Last = &last
		}
	}
	return status
}

func (s *URLTest) BusinessPreferenceStatus(now time.Time) *BusinessPreferenceStatus {
	if s.business == nil {
		return nil
	}
	status := s.business.snapshot(now)
	g := s.group
	if g == nil {
		return status
	}
	freshWindow := g.dialFreshWindow()
	usable := func(leaf adapter.Outbound) bool {
		if !isBusinessProxy(leaf) || !slices.Contains(leaf.Network(), N.NetworkTCP) {
			return false
		}
		if current, ok := g.outbound.Outbound(leaf.Tag()); !ok || current != leaf {
			return false
		}
		h := g.history.LoadProbeHistory(leaf.Tag(), g.ProbeLink())
		return h != nil && h.Delay > 0 && !now.Before(h.Time) && now.Sub(h.Time) <= freshWindow
	}
	primary := businessStatusLeaf(s)
	if primary == nil {
		return status
	}
	for _, candidate := range g.outbounds {
		leaf := businessStatusLeaf(candidate)
		if leaf != primary && usable(leaf) {
			status.HasBackup = true
			break
		}
	}
	return status
}

// Reading the card must not select an outbound or start a probe.
func businessStatusLeaf(leaf adapter.Outbound) adapter.Outbound {
	for range 64 {
		switch outbound := leaf.(type) {
		case *URLTest:
			g := outbound.group
			if g == nil {
				return nil
			}
			leaf = g.current(N.NetworkTCP)
		case *Selector:
			leaf = outbound.Selected(N.NetworkTCP)
		case adapter.OutboundGroup:
			return nil
		default:
			return leaf
		}
	}
	return nil
}
