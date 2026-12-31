package outboundgroup

import "time"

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

