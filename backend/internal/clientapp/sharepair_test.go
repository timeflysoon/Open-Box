package clientapp

import (
	"context"
	"errors"
	"testing"
)

// 511:SharePairGet/Post 用服务器档案现拼链接;配对码/代数由 SharePairGet 或 ShareCodes 首次生成。
func TestSharePairErrors(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	rid, _ := e.s.RouterID(ctx)
	if _, err := e.s.SharePairGet(ctx, rid, "nope"); !errors.Is(err, ErrPairUnpaired) {
		t.Fatalf("不存在的服务器: %v", err)
	}
	// 没有 address 拼不出链接:unpaired
	*e.servers = append(*e.servers, map[string]any{"id": "noaddr", "enabled": true, "name": "N", "protocol": "mixed", "port": 18081})
	if _, err := e.s.SharePairGet(ctx, rid, "noaddr"); !errors.Is(err, ErrPairUnpaired) {
		t.Fatalf("拼不出链接: %v", err)
	}
	// share-codes 仍可给没有 address 的服务器出码
	if out, err := e.s.ShareCodes(ctx, map[string]string{"noaddr": "x"}); err != nil || out["noaddr"].PairCode == "" {
		t.Fatalf("share-codes 应接受: %+v %v", out, err)
	}
}
