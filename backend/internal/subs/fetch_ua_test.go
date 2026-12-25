package subs

import (
	"context"
	"errors"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func TestFetchAndParseRetriesUserAgents(t *testing.T) {
	var got []string
	s := &Service{fetch: func(_ context.Context, _, ua string) (*sub.Fetched, error) {
		got = append(got, ua)
		if len(got) < 5 {
			return nil, errors.New("HTTP 403")
		}
		return &sub.Fetched{Body: []byte("trojan://p@t.example.com:443#T")}, nil
	}}
	f, res, err := s.fetchAndParse(context.Background(), "https://x.example/sub", "")
	if err != nil || f == nil || len(res.Nodes) != 1 {
		t.Fatalf("f=%+v res=%+v err=%v", f, res, err)
	}
	if len(got) != 5 || got[0] != sub.SubscriptionUserAgents[0] || got[1] != sub.SubscriptionUserAgents[0] ||
		got[2] != sub.SubscriptionUserAgents[1] || got[4] != sub.SubscriptionUserAgents[2] {
		t.Fatalf("UA 顺序=%v", got)
	}
	// 用户指定 UA 时同一 UA 尝试两次。
	got = nil
	s.fetch = func(_ context.Context, _, ua string) (*sub.Fetched, error) {
		got = append(got, ua)
		return nil, errors.New("HTTP 403")
	}
	if _, _, err := s.fetchAndParse(context.Background(), "https://x.example/sub", "my-ua"); err == nil || len(got) != 2 {
		t.Fatalf("err=%v tried=%v", err, got)
	}
}
