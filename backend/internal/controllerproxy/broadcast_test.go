package controllerproxy

import (
	"bytes"
	"context"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type kernelDial struct {
	Path, RawQuery, Auth, Cookie, Origin string
}

// broadcastKernel 是假的内核控制接口：接受任意 WS 路径，记录上游拨号并允许测试推帧/断开上游。
type broadcastKernel struct {
	*httptest.Server
	secret string
	mu     sync.Mutex
	dials  int
	active int
	seen   []kernelDial
	live   map[*websocket.Conn]bool
}

func newBroadcastKernel(t *testing.T, secret string) *broadcastKernel {
	t.Helper()
	k := &broadcastKernel{secret: secret, live: make(map[*websocket.Conn]bool)}
	k.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "" {
			http.NotFound(w, r)
			return
		}
		if k.secret != "" && r.Header.Get("Authorization") != "Bearer "+k.secret && r.URL.Query().Get("token") != k.secret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		k.mu.Lock()
		k.dials++
		k.seen = append(k.seen, kernelDial{r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("Origin")})
		k.mu.Unlock()
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		k.mu.Lock()
		k.active++
		k.live[c] = true
		k.mu.Unlock()
		for {
			if _, _, err := c.Read(context.Background()); err != nil {
				break
			}
		}
		_ = c.CloseNow()
		k.mu.Lock()
		delete(k.live, c)
		k.active--
		k.mu.Unlock()
	}))
	t.Cleanup(func() {
		k.CloseAll()
		k.Server.Close()
	})
	return k
}

func (k *broadcastKernel) dialCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.dials
}

func (k *broadcastKernel) activeCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.active
}

func (k *broadcastKernel) lastDial() kernelDial {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.seen) == 0 {
		return kernelDial{}
	}
	return k.seen[len(k.seen)-1]
}

func (k *broadcastKernel) CloseAll() int {
	k.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(k.live))
	for c := range k.live {
		conns = append(conns, c)
	}
	k.mu.Unlock()
	for _, c := range conns {
		_ = c.CloseNow()
	}
	return len(conns)
}

func (k *broadcastKernel) send(t *testing.T, typ websocket.MessageType, msg string) {
	t.Helper()
	k.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(k.live))
	for c := range k.live {
		conns = append(conns, c)
	}
	k.mu.Unlock()
	if len(conns) == 0 {
		t.Fatalf("没有上游连接可发帧")
	}
	for _, c := range conns {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := c.Write(ctx, typ, []byte(msg))
		cancel()
		if err != nil {
			t.Fatalf("假内核发帧失败: %v", err)
		}
	}
}

func newProxyWithHandler(t *testing.T, resolve Resolver) (*httptest.Server, *Handler) {
	t.Helper()
	mux := http.NewServeMux()
	h := New(resolve)
	mux.Handle(PrefixREST+"/", h.REST())
	mux.Handle(PrefixREST, h.REST())
	mux.Handle(PrefixWS+"/", h.WS())
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s, h
}

func dialBroadcastClient(t *testing.T, base, path string, hdr map[string]string) *websocket.Conn {
	t.Helper()
	host := strings.TrimPrefix(base, "http://")
	h := http.Header{}
	h.Set("Origin", "http://"+host)
	for k, v := range hdr {
		h.Set(k, v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, "ws://"+host+path, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatalf("客户端连 %s 失败: %v (resp=%v)", path, err, resp)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func readBroadcastMessage(t *testing.T, c *websocket.Conn) (websocket.MessageType, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("客户端读帧失败: %v", err)
	}
	return typ, string(data)
}

func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", msg)
}

func roomCount(h *Handler) int {
	h.broadcastMu.Lock()
	defer h.broadcastMu.Unlock()
	return len(h.broadcastRooms)
}

func roomSubCount(h *Handler, key string) int {
	h.broadcastMu.Lock()
	defer h.broadcastMu.Unlock()
	r := h.broadcastRooms[key]
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.subs)
}

func totalSubCount(h *Handler) int {
	h.broadcastMu.Lock()
	defer h.broadcastMu.Unlock()
	n := 0
	for _, r := range h.broadcastRooms {
		r.mu.Lock()
		n += len(r.subs)
		r.mu.Unlock()
	}
	return n
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestCanUseSharedBroadcastWS(t *testing.T) {
	mk := func(method, upgrade, version, key, sub, ext string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://example.test/api/controller-ws/connections", nil)
		r.Method = method
		if upgrade != "" {
			r.Header.Set("Upgrade", upgrade)
		}
		if version != "" {
			r.Header.Set("Sec-WebSocket-Version", version)
		}
		if key != "" {
			r.Header.Set("Sec-WebSocket-Key", key)
		}
		if sub != "" {
			r.Header.Set("Sec-WebSocket-Protocol", sub)
		}
		if ext != "" {
			r.Header.Set("Sec-WebSocket-Extensions", ext)
		}
		return r
	}
	cases := []struct {
		name string
		req  *http.Request
		want bool
	}{
		{"普通浏览器握手", mk("GET", "websocket", "13", "abc", "", "permessage-deflate; client_max_window_bits"), true},
		{"Upgrade 大小写", mk("GET", "WebSocket", "13", "abc", "", ""), true},
		{"多扩展全为允许", mk("GET", "websocket", "13", "abc", "", "permessage-deflate, permessage-deflate; client_max_window_bits=12"), true},
		{"带子协议回退", mk("GET", "websocket", "13", "abc", "chat", ""), false},
		{"子协议加压缩也回退", mk("GET", "websocket", "13", "abc", "chat", "permessage-deflate"), false},
		{"未知扩展回退", mk("GET", "websocket", "13", "abc", "", "x-custom"), false},
		{"允许和未知扩展混合回退", mk("GET", "websocket", "13", "abc", "", "permessage-deflate, x-custom"), false},
		{"版本不是 13", mk("GET", "websocket", "12", "abc", "", ""), false},
		{"缺 Key", mk("GET", "websocket", "13", "", "", ""), false},
		{"方法不是 GET", mk("POST", "websocket", "13", "abc", "", ""), false},
		{"Upgrade 不含 websocket", mk("GET", "h2c", "13", "abc", "", ""), false},
	}
	for _, tc := range cases {
		if got := canUseSharedBroadcastWS(tc.req); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestNormalizeSharedBroadcastWSURL(t *testing.T) {
	cases := []struct {
		path, raw, want string
		ok              bool
	}{
		{"/connections", "", "/connections", true},
		{"/connections", "interval=1000", "/connections?interval=1000", true},
		{"/connections", "interval=999", "/connections", true},
		{"/connections", "interval=1000&interval=2000", "/connections?interval=1000", true},
		{"/connections", "interval=999&interval=1000", "/connections", true},
		{"/connections", "interval=", "/connections", true},
		{"/connections", "foo=bar&token=secret&api_key=x&APIKEY=y&secret=z&targetBase=t", "/connections", true},
		{"/connections", "foo=bar&interval=1000&token=evil", "/connections?interval=1000", true},
		{"/connections", "interval=1500&foo=1", "/connections?interval=1500", true},
		{"/memory", "", "/memory", true},
		{"/memory", "interval=1000&foo=bar", "/memory", true},
		{"/traffic", "foo=bar", "/traffic", true},
		{"/logs", "", "", false},
		{"/Connections", "", "", false},
		{"/connections/", "", "", false},
		{"/ws", "", "", false},
	}
	for _, tc := range cases {
		q, err := url.ParseQuery(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := normalizeSharedBroadcastWSURL(tc.path, q)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s?%s: got (%q,%v) want (%q,%v)", tc.path, tc.raw, got, ok, tc.want, tc.ok)
		}
	}
	for _, v := range []string{"500", "1000", "1500", "2000", "3000", "5000", "10000"} {
		q := url.Values{"interval": []string{v}}
		if got, ok := normalizeSharedBroadcastWSURL("/connections", q); !ok || got != "/connections?interval="+v {
			t.Errorf("允许值 %s 应保留: %q %v", v, got, ok)
		}
	}
}

func TestSharedBroadcastReusesOneUpstreamAndBroadcasts(t *testing.T) {
	k := newBroadcastKernel(t, "ks3cret")
	addr := strings.TrimPrefix(k.URL, "http://")
	srv, h := newProxyWithHandler(t, fixed(addr, "ks3cret"))

	c1 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/connections?foo=bar&token=evil&interval=1000", map[string]string{"Cookie": "openbox_session=PANELSECRET"})
	c2 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/connections?interval=1000&token=other", nil)
	c3 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/connections?interval=1000", nil)
	waitFor(t, func() bool { return k.dialCount() == 1 && k.activeCount() == 1 }, "三个客户端应只建立一条上游连接")
	if d := k.lastDial(); d.Path != "/connections" || d.RawQuery != "interval=1000&token=ks3cret" ||
		d.Auth != "Bearer ks3cret" || d.Cookie != "" || d.Origin != "http://"+addr {
		t.Fatalf("上游握手不对: %+v", d)
	}

	k.send(t, websocket.MessageText, `{"connections":[]}`)
	for i, c := range []*websocket.Conn{c1, c2, c3} {
		typ, msg := readBroadcastMessage(t, c)
		if typ != websocket.MessageText || msg != `{"connections":[]}` {
			t.Errorf("客户端 %d 第 1 帧不对: %v %q", i, typ, msg)
		}
	}
	k.send(t, websocket.MessageBinary, "bin-frame")
	for i, c := range []*websocket.Conn{c1, c2, c3} {
		typ, msg := readBroadcastMessage(t, c)
		if typ != websocket.MessageBinary || msg != "bin-frame" {
			t.Errorf("客户端 %d 二进制帧不对: %v %q", i, typ, msg)
		}
	}

	// 新订阅者 2 秒内加入，应立刻拿到最近一帧（二进制帧），且不增加上游连接。
	c4 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/connections?interval=1000", nil)
	typ, msg := readBroadcastMessage(t, c4)
	if typ != websocket.MessageBinary || msg != "bin-frame" {
		t.Fatalf("新订阅者应收到最近帧: %v %q", typ, msg)
	}
	if k.dialCount() != 1 || k.activeCount() != 1 {
		t.Fatalf("补发最近帧不该新建上游: dials=%d active=%d", k.dialCount(), k.activeCount())
	}

	// 断开一个客户端，其余仍共享同一条上游并继续收帧。
	_ = c1.CloseNow()
	waitFor(t, func() bool { return roomSubCount(h, "/connections?interval=1000") == 3 }, "断开一个后应剩三个订阅者")
	if k.dialCount() != 1 || k.activeCount() != 1 {
		t.Fatalf("断开一个客户端不该断开上游: dials=%d active=%d", k.dialCount(), k.activeCount())
	}
	k.send(t, websocket.MessageText, "after-disconnect")
	for i, c := range []*websocket.Conn{c2, c3, c4} {
		if _, got := readBroadcastMessage(t, c); got != "after-disconnect" {
			t.Errorf("剩余客户端 %d 应继续收到帧: %q", i, got)
		}
	}

	// 全部断开后引用清零，房间和上游连接都应关闭。
	for _, c := range []*websocket.Conn{c2, c3, c4} {
		_ = c.CloseNow()
	}
	waitFor(t, func() bool { return k.activeCount() == 0 && roomCount(h) == 0 }, "全部断开后上游应归零并删除房间")

	// 再次连接应新建房间并重新拨号。
	c5 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/connections?interval=1000", nil)
	waitFor(t, func() bool {
		return k.dialCount() == 2 && k.activeCount() == 1 && roomSubCount(h, "/connections?interval=1000") == 1
	}, "重连应新建上游")
	k.send(t, websocket.MessageText, "fresh")
	if _, got := readBroadcastMessage(t, c5); got != "fresh" {
		t.Fatalf("重连后应正常收到帧: %q", got)
	}
}

func TestSharedBroadcastRecentFrameExpiresAfter2s(t *testing.T) {
	k := newBroadcastKernel(t, "s")
	addr := strings.TrimPrefix(k.URL, "http://")
	srv, h := newProxyWithHandler(t, fixed(addr, "s"))

	c1 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/connections", nil)
	waitFor(t, func() bool { return roomSubCount(h, "/connections") == 1 && k.activeCount() == 1 }, "第一个客户端应就绪")
	k.send(t, websocket.MessageText, "first")
	if _, got := readBroadcastMessage(t, c1); got != "first" {
		t.Fatalf("第一帧: %q", got)
	}
	time.Sleep(broadcastRecentFrameWindow + 120*time.Millisecond)
	c2 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/connections", nil)
	waitFor(t, func() bool { return roomSubCount(h, "/connections") == 2 }, "第二个客户端应就绪")
	k.send(t, websocket.MessageText, "second")
	if _, got := readBroadcastMessage(t, c2); got != "second" {
		t.Fatalf("超过 2 秒不应补发旧帧，应收到新帧: %q", got)
	}
	if _, got := readBroadcastMessage(t, c1); got != "second" {
		t.Fatalf("原客户端应收到新帧: %q", got)
	}
}

func TestSharedBroadcastEligibilityAndRooms(t *testing.T) {
	k := newBroadcastKernel(t, "s")
	addr := strings.TrimPrefix(k.URL, "http://")
	srv, h := newProxyWithHandler(t, fixed(addr, "s"))

	var conns []net.Conn
	openRaw := func(path string, hdr map[string]string) {
		conn, _, resp := dialWS(t, srv.URL, path, hdr)
		if resp.StatusCode != 101 {
			t.Fatalf("%s 应升级成功: %d", path, resp.StatusCode)
		}
		conns = append(conns, conn)
	}
	closeAndWait := func() {
		for _, c := range conns {
			_ = c.Close()
		}
		conns = nil
		waitFor(t, func() bool { return k.activeCount() == 0 && roomCount(h) == 0 && totalSubCount(h) == 0 }, "关闭客户端后上游与房间应清空")
	}
	type pair struct {
		path string
		hdr  map[string]string
	}
	scenario := func(name string, pairs []pair, wantDials int) {
		t.Helper()
		before := k.dialCount()
		for _, p := range pairs {
			openRaw(p.path, p.hdr)
		}
		waitFor(t, func() bool {
			if k.dialCount()-before != wantDials || k.activeCount() != wantDials {
				return false
			}
			if wantDials < len(pairs) {
				return totalSubCount(h) == len(pairs)
			}
			return true
		}, name)
		closeAndWait()
	}

	scenario("日志不共享", []pair{{"/api/controller-ws/logs", nil}, {"/api/controller-ws/logs", nil}}, 2)
	scenario("memory 共享", []pair{{"/api/controller-ws/memory", nil}, {"/api/controller-ws/memory", nil}}, 1)
	scenario("traffic 共享", []pair{{"/api/controller-ws/traffic", nil}, {"/api/controller-ws/traffic", nil}}, 1)
	scenario("无参 connections 共享", []pair{{"/api/controller-ws/connections", nil}, {"/api/controller-ws/connections", nil}}, 1)
	scenario("非法 interval 并入无参房间", []pair{{"/api/controller-ws/connections?interval=999", nil}, {"/api/controller-ws/connections", nil}}, 1)
	scenario("合法 interval 独立房间", []pair{{"/api/controller-ws/connections?interval=1000", nil}, {"/api/controller-ws/connections", nil}}, 2)
	scenario("重复 interval 取第一个", []pair{{"/api/controller-ws/connections?interval=1000&interval=2000", nil}, {"/api/controller-ws/connections?interval=1000", nil}}, 1)
	scenario("未知 query 被丢弃", []pair{{"/api/controller-ws/connections?foo=bar", nil}, {"/api/controller-ws/connections", nil}}, 1)
	scenario("认证 query 被丢弃", []pair{{"/api/controller-ws/connections?token=evil&secret=x&api_key=y&targetBase=z", nil}, {"/api/controller-ws/connections", nil}}, 1)
	scenario("子协议回退直连", []pair{
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Protocol": "chat"}},
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Protocol": "chat"}},
	}, 2)
	scenario("子协议加扩展也回退直连", []pair{
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Protocol": "chat", "Sec-WebSocket-Extensions": "permessage-deflate"}},
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Protocol": "chat", "Sec-WebSocket-Extensions": "permessage-deflate"}},
	}, 2)
	scenario("permessage-deflate 允许共享", []pair{
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Extensions": "permessage-deflate; client_max_window_bits"}},
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Extensions": "permessage-deflate; client_max_window_bits"}},
	}, 1)
	scenario("多个允许扩展仍共享", []pair{
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Extensions": "permessage-deflate, permessage-deflate; client_max_window_bits=12"}},
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Extensions": "permessage-deflate, permessage-deflate; client_max_window_bits=12"}},
	}, 1)
	scenario("未知扩展回退直连", []pair{
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Extensions": "x-custom"}},
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Extensions": "x-custom"}},
	}, 2)
	scenario("允许加未知扩展回退直连", []pair{
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Extensions": "permessage-deflate, x-custom"}},
		{"/api/controller-ws/connections", map[string]string{"Sec-WebSocket-Extensions": "permessage-deflate, x-custom"}},
	}, 2)
}

func TestSharedBroadcastUpstreamCloseAndDialFailureLog(t *testing.T) {
	k := newBroadcastKernel(t, "s")
	addr := strings.TrimPrefix(k.URL, "http://")
	srv, h := newProxyWithHandler(t, fixed(addr, "s"))

	c1 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/memory", nil)
	c2 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/memory", nil)
	waitFor(t, func() bool { return k.dialCount() == 1 && k.activeCount() == 1 && totalSubCount(h) == 2 }, "两个 memory 客户端共享上游")

	if n := k.CloseAll(); n == 0 {
		t.Fatalf("CloseAll 没有可关闭的上游连接")
	}
	for i, c := range []*websocket.Conn{c1, c2} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _, err := c.Read(ctx)
		cancel()
		if err == nil {
			t.Fatalf("客户端 %d 应收到上游关闭", i)
		}
		if websocket.CloseStatus(err) != websocket.StatusGoingAway || !strings.Contains(err.Error(), "upstream closed") {
			t.Errorf("客户端 %d 应收到 1001 upstream closed: %v", i, err)
		}
	}
	waitFor(t, func() bool { return k.activeCount() == 0 && roomCount(h) == 0 }, "上游关闭后房间应清理")

	c3 := dialBroadcastClient(t, srv.URL, "/api/controller-ws/memory", nil)
	waitFor(t, func() bool { return k.dialCount() == 2 && k.activeCount() == 1 && roomSubCount(h, "/memory") == 1 }, "恢复后重连应新建上游")
	k.send(t, websocket.MessageText, `{"rss":1}`)
	if _, got := readBroadcastMessage(t, c3); got != `{"rss":1}` {
		t.Fatalf("恢复后应正常收帧: %q", got)
	}
	_ = c3.CloseNow()
	waitFor(t, func() bool { return k.activeCount() == 0 && roomCount(h) == 0 }, "收尾清理")

	// 上游拨号失败：客户端得到 1001 upstream closed，日志写拨号失败且不泄露 secret。
	buf := &lockedBuffer{}
	old := log.Writer()
	log.SetOutput(buf)
	defer log.SetOutput(old)

	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadAddr := strings.TrimPrefix(dead.URL, "http://")
	dead.Close()
	srv2, _ := newProxyWithHandler(t, fixed(deadAddr, "supers3cret"))
	c := dialBroadcastClient(t, srv2.URL, "/api/controller-ws/connections", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err := c.Read(ctx)
	cancel()
	if err == nil || websocket.CloseStatus(err) != websocket.StatusInternalError || !strings.Contains(err.Error(), "upstream unavailable") {
		t.Fatalf("拨号失败应 close 1011 upstream unavailable: %v", err)
	}
	waitFor(t, func() bool { return strings.Contains(buf.String(), "[controller-ws] upstream dial failed (") }, "应记录上游拨号失败日志")
	out := buf.String()
	if !strings.Contains(out, "token=[REDACTED]") {
		t.Errorf("日志应脱敏 token: %s", out)
	}
	if strings.Contains(out, "supers3cret") || strings.Contains(out, url.QueryEscape("supers3cret")) {
		t.Errorf("日志泄露了 secret: %s", out)
	}
}
