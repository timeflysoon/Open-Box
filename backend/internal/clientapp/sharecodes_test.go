package clientapp

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/shareservers"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

const (
	linkA = "ss://YWVzLTI1Ni1nY206cGFzc3dvcmQ@203.0.113.7:8388#%E5%AE%B6"
	linkB = "vless://11111111-2222-3333-4444-555555555555@203.0.113.7:443?security=reality#b"
)

type shareEnv struct {
	s       *Service
	dir     string
	servers *[]any
}

func shareServer(id, name, proto, addr string) map[string]any {
	m := map[string]any{"id": id, "enabled": true, "name": name, "protocol": proto, "port": 18080, "address": addr}
	switch proto {
	case "vless":
		m["uuid"] = "11111111-2222-4333-8444-555555555555"
	case "mixed":
		m["username"], m["password"] = "u", "p"
	case "hysteria2":
		m["password"] = "pw"
	}
	return m
}

// shareSvc 搭一个档案里有 a、b 两台共享服务器的服务;*servers 可以在测试里改。
func shareSvc(t *testing.T) *shareEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	servers := []any{
		shareServer("a", "A", "vless", "a.example.com"),
		shareServer("b", "B", "mixed", "b.example.com"),
	}
	s := &Service{
		Store:     st,
		Profile:   func(context.Context) (map[string]any, error) { return map[string]any{"servers": servers}, nil },
		LAN:       func() ([]string, []string) { return []string{"192.168.5.1"}, []string{"192.168.5.0/24"} },
		PanelPort: 3036,
		KDFIter:   testIter,
		Now:       func() time.Time { return time.UnixMilli(1760000000000) },
	}
	return &shareEnv{s: s, dir: dir, servers: &servers}
}

func openShareLink(t *testing.T, pairCode, rid, sid, sealed string) string {
	t.Helper()
	key, err := shareDeriveKey(pairCode, rid, sid)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(raw) < 12+16 {
		t.Fatalf("sealed 不是合法密文: %v", err)
	}
	blk, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(blk)
	plain, err := g.Open(nil, raw[:12], raw[12:], nil)
	if err != nil {
		t.Fatalf("配对码应能解开 %s: %v", sid, err)
	}
	return string(plain)
}

func TestShareCodesFirstIssue(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	out, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA, "b": linkB})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 {
		t.Fatalf("两台都应有: %+v", out)
	}
	rid, _ := e.s.RouterID(ctx)
	for _, id := range []string{"a", "b"} {
		sl := out[id]
		if !validPairCode(sl.PairCode) || !validGen(sl.Gen) || sl.Gen == "0000000000000001" {
			t.Fatalf("%s 的配对码 / 代数不合格: %+v", id, sl)
		}
		want := map[string]string{"a": linkA, "b": linkB}[id]
		if got := openShareLink(t, sl.PairCode, rid, id, sl.Sealed); got != want {
			t.Fatalf("%s 明文 = %q, 想要 %q", id, got, want)
		}
	}
	if out["a"].PairCode == out["b"].PairCode {
		t.Fatal("每台服务器自己的配对码,不该相同")
	}
	// 状态里只有配对码/代数/连接摘要,没有明文链接
	raw, _ := os.ReadFile(filepath.Join(e.dir, "client-app.json"))
	if strings.Contains(string(raw), "203.0.113.7") || strings.Contains(string(raw), "password") {
		t.Fatal("状态文件里不能有明文链接")
	}
}

func TestShareCodesStableAndFreshSeal(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	first, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA})
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(e.dir, "client-app.json")
	before, _ := os.ReadFile(statePath)
	again, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA})
	if err != nil {
		t.Fatal(err)
	}
	if again["a"].PairCode != first["a"].PairCode || again["a"].Gen != first["a"].Gen {
		t.Fatalf("同一条链接配对码/代数不变: %+v vs %+v", again["a"], first["a"])
	}
	if again["a"].Sealed == first["a"].Sealed {
		t.Fatal("每次出码应重新随机 IV 封包")
	}
	if after, _ := os.ReadFile(statePath); string(after) != string(before) {
		t.Fatal("状态没变不该写盘")
	}
	// 服务器连接信息变了(换 uuid):配对码不变、代数轮换
	srv := (*e.servers)[0].(map[string]any)
	srv["uuid"] = "22222222-2222-4333-8444-555555555555"
	changed, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA})
	if err != nil {
		t.Fatal(err)
	}
	c := changed["a"]
	if c.PairCode != first["a"].PairCode || c.Gen == first["a"].Gen {
		t.Fatalf("连接变化应只换代数: %+v vs %+v", c, first["a"])
	}
	rid, _ := e.s.RouterID(ctx)
	if got := openShareLink(t, c.PairCode, rid, "a", c.Sealed); got != linkA {
		t.Fatalf("新封包明文 = %q", got)
	}
}

func TestShareCodesSkipsUnacceptable(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	long := strings.Repeat("x", MaxShareLinkLen+1)
	atLimit := strings.Repeat("y", MaxShareLinkLen)
	out, err := e.s.ShareCodes(ctx, map[string]string{
		"a":       linkA,
		"b":       "",
		"ghost":   linkB,
		"bad id!": linkB,
		"long":    long,
		"bad":     "ss://\xff\xfe",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out["a"].PairCode == "" {
		t.Fatalf("只应有 a: %+v", out)
	}
	*e.servers = append(*e.servers, shareServer("edge", "E", "mixed", "e.example.com"))
	out, err = e.s.ShareCodes(ctx, map[string]string{"edge": atLimit})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out["edge"]; !ok || len(out) != 1 {
		t.Fatalf("4096 字符应收: %+v", out)
	}
}

func TestShareCodesPruneRemovedServers(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	if _, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA, "b": linkB}); err != nil {
		t.Fatal(err)
	}
	*e.servers = (*e.servers)[:1]
	if _, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA}); err != nil {
		t.Fatal(err)
	}
	var st state
	e.s.Store.Load(stateFile, &st)
	if st.Shares["b"] != nil || st.Shares["a"] == nil {
		t.Fatalf("b 的状态应被清掉、a 保留: %+v", st.Shares)
	}
}

func TestSharePairingFlow(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	rid, _ := e.s.RouterID(ctx)
	// GET pair 首次访问就建配对码/代数
	nonce, err := e.s.SharePairGet(ctx, rid, "a")
	if err != nil || !validGen(nonce) {
		t.Fatalf("SharePairGet: %q %v", nonce, err)
	}
	sc, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA})
	if err != nil {
		t.Fatal(err)
	}
	sl := sc["a"]
	if sl.Gen != nonce {
		t.Fatalf("share-codes 应沿用同一代数: %q vs %q", sl.Gen, nonce)
	}
	key, _ := shareDeriveKey(sl.PairCode, rid, "a")
	proof := string(pairProof(key, nonce))
	if err := e.s.Store.PutSettingRaw("config/corner-radius", "24"); err != nil {
		t.Fatal(err)
	}
	sealed, err := e.s.SharePairPost(ctx, rid, "a", nonce, proof)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(sealed)
	blk, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(blk)
	plain, err := g.Open(nil, raw[:12], raw[12:], nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(plain, &doc); err != nil || doc["gen"] != nonce {
		t.Fatalf("pair 明文: %s %v", plain, err)
	}
	wantLink := shareservers.BuildShareLink((*e.servers)[0].(map[string]any))
	if doc["link"] != wantLink {
		t.Fatalf("pair link = %v, 想要 %q", doc["link"], wantLink)
	}
	if doc["globalRadius"] != float64(24) {
		t.Fatalf("pair globalRadius = %v, 想要 24", doc["globalRadius"])
	}
	if _, err := e.s.SharePairPost(ctx, rid, "a", "0000000000000000", proof); !errors.Is(err, ErrPairExpired) {
		t.Fatalf("bad nonce: %v", err)
	}
	var bad *PairBadCodeError
	if _, err := e.s.SharePairPost(ctx, rid, "a", nonce, "bad"); !errors.As(err, &bad) {
		t.Fatalf("bad proof: %v", err)
	}
	if _, err := e.s.SharePairGet(ctx, strings.Repeat("0", 32), "a"); !errors.Is(err, ErrSyncNotFound) {
		t.Fatalf("wrong router: %v", err)
	}
	// 停用的服务器不能配对
	(*e.servers)[0].(map[string]any)["enabled"] = false
	if _, err := e.s.SharePairGet(ctx, rid, "a"); !errors.Is(err, ErrPairUnpaired) {
		t.Fatalf("disabled server: %v", err)
	}
}

func TestShareCodesConcurrentFirstIssue(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	res := make([]map[string]ShareSeal, 8)
	for i := range res {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := e.s.ShareCodes(ctx, map[string]string{"a": linkA})
			if err != nil {
				t.Error(err)
			}
			res[i] = r
		}()
	}
	wg.Wait()
	for i := 1; i < len(res); i++ {
		if res[i]["a"].PairCode != res[0]["a"].PairCode || res[i]["a"].Gen != res[0]["a"].Gen {
			t.Fatalf("并发的第一次出码应得到同一组配对码/代数: %+v vs %+v", res[i]["a"], res[0]["a"])
		}
	}
}

func TestShareCodesByServerIDs(t *testing.T) {
	e := shareSvc(t)
	ctx := context.Background()
	out, err := e.s.ShareCodesByServerIDs(ctx, []string{"a", "b", "ghost"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out["a"].PairCode == "" || out["b"].PairCode == "" {
		t.Fatalf("按 id 出码应覆盖 a/b 且忽略 ghost: %+v", out)
	}
	rid, _ := e.s.RouterID(ctx)
	if got := openShareLink(t, out["a"].PairCode, rid, "a", out["a"].Sealed); got != shareservers.BuildShareLink(shareServer("a", "A", "vless", "a.example.com")) {
		t.Fatalf("a 的封包链接应由后端现拼: %q", got)
	}
	if got := openShareLink(t, out["b"].PairCode, rid, "b", out["b"].Sealed); got != shareservers.BuildShareLink(shareServer("b", "B", "mixed", "b.example.com")) {
		t.Fatalf("b 的封包链接应由后端现拼: %q", got)
	}
	empty, err := e.s.ShareCodesByServerIDs(ctx, []string{"ghost"})
	if err != nil || len(empty) != 0 {
		t.Fatalf("未知 id 只回空表: %v %+v", err, empty)
	}
}
