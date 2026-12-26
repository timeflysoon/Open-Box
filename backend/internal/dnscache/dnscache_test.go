package dnscache

import (
	"context"
	"errors"
	"testing"
)

func TestFlushLayersIndependent(t *testing.T) {
	var order []string
	l := Layers{
		Kernel:   func(context.Context) error { order = append(order, "k"); return errors.New("连不上") },
		Dnsmasq:  func(context.Context) bool { order = append(order, "d"); return true },
		Resolved: func(context.Context) bool { order = append(order, "r"); return false },
	}
	got := l.Flush(context.Background())
	if got != (Result{Dnsmasq: true}) || !got.Any() || len(order) != 3 {
		t.Fatalf("%+v %v", got, order)
	}
}

func TestFlushNilLayersAndNone(t *testing.T) {
	if r := (Layers{}).Flush(context.Background()); r.Any() {
		t.Fatalf("%+v", r)
	}
	r := Layers{Kernel: func(context.Context) error { return nil }}.Flush(context.Background())
	if r != (Result{Kernel: true}) {
		t.Fatalf("%+v", r)
	}
}

func TestFlushPassesDeadline(t *testing.T) {
	Layers{
		Kernel:   func(c context.Context) error { assertDeadline(t, c); return nil },
		Dnsmasq:  func(c context.Context) bool { assertDeadline(t, c); return true },
		Resolved: func(c context.Context) bool { assertDeadline(t, c); return true },
	}.Flush(context.Background())
}

func assertDeadline(t *testing.T, c context.Context) {
	t.Helper()
	if _, ok := c.Deadline(); !ok {
		t.Fatal("每一层都该带超时")
	}
}

func TestFlush521OrderAndRewrite(t *testing.T) {
	var order []string
	got := Layers{
		NodeDirect: func(context.Context) bool { order = append(order, "n"); return true },
		Kernel:     func(context.Context) error { order = append(order, "k"); return nil },
		Rewrite:    func(context.Context) bool { order = append(order, "w"); return true },
		Dnsmasq:    func(context.Context) bool { order = append(order, "d"); return true },
		Resolved:   func(context.Context) bool { order = append(order, "r"); return false },
	}.Flush(context.Background())
	want := Result{Kernel: true, Rewrite: true, Dnsmasq: true, NodeDirectUpdated: true}
	if got != want || len(order) != 5 || order[0] != "n" || order[1] != "k" || order[2] != "w" || order[3] != "d" || order[4] != "r" {
		t.Fatalf("got=%+v order=%v", got, order)
	}
	if !got.Any() {
		t.Fatal("内核/dnsmasq 成功应当 Any")
	}
	if (Result{Rewrite: true}).Any() {
		t.Fatal("rewrite 单独成功不算清到缓存层")
	}
}
