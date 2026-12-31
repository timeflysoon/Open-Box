package group

import (
	"github.com/sagernet/sing-box/common/urltest"
	"testing"
)

func TestOpenBoxBandwidthScratchClearsTriedAndNames(t *testing.T) {
	var c balanceCandidates
	c.add(2, "tried", urltest.ProbeQuality{Delay: 50}, true)
	c.add(1, "available", urltest.ProbeQuality{Delay: 90}, false)
	if len(c.probes) != 2 || len(c.tags) != 1 || c.indices[0] != 1 || !c.tried["tried"] {
		t.Fatal("tried members must inform the floor but never enter the eligible tier")
	}
	tags := c.tags
	c.reset()
	if tags[0] != "" || len(c.probes)+len(c.indices)+len(c.tried)+len(c.tags) != 0 {
		t.Fatal("previous selection retained in reusable scratch")
	}
	c.add(0, "tried", urltest.ProbeQuality{}, false)
	if len(c.tags) != 1 || c.tried["tried"] || c.probes["tried"].Delay != 0 {
		t.Fatal("previous attempt polluted the next pick")
	}
}
