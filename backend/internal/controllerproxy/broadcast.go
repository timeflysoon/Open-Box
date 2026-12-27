package controllerproxy

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// 526 对 /connections、/memory、/traffic 的 WebSocket 做了按规范 URL 复用的广播房间：
// 同一房间只维持一条到内核的上游连接，读到的帧广播给所有订阅者；/logs 等路径保持原直连。
// 下面实现沿用同一规则（握手资格、interval 白名单、2 秒内最近帧补发、引用清零关闭上游）。

const (
	broadcastRecentFrameWindow = 2 * time.Second
	broadcastWriteTimeout      = 5 * time.Second
	broadcastSubscriberBuffer  = 32
	broadcastReadLimit         = 4 << 20
)

var sharedWSIntervalAllowed = map[string]bool{
	"500": true, "1000": true, "1500": true, "2000": true,
	"3000": true, "5000": true, "10000": true,
}

// canUseSharedBroadcastWS 判断握手是否满足 526 的共享广播入口资格。
// 有子协议或 permessage-deflate 之外的扩展时回退原来的逐个转发路径。
func canUseSharedBroadcastWS(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	if !strings.Contains(strings.ToLower(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		return false
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key")) == "" {
		return false
	}
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(v, ",") {
			if strings.TrimSpace(part) != "" {
				return false
			}
		}
	}
	for _, v := range r.Header.Values("Sec-WebSocket-Extensions") {
		for _, item := range strings.Split(v, ",") {
			name, _, _ := strings.Cut(item, ";")
			if strings.TrimSpace(name) == "" {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(name), "permessage-deflate") {
				return false
			}
		}
	}
	return true
}

// normalizeSharedBroadcastWSURL 把路径与 query 规范成房间键，同时也是发给内核的上游 URL。
// 只接受 /connections、/memory、/traffic；/connections 仅保留首个合法的 interval，
// 非法 interval 与其他 query（包括认证参数、targetBase 等）全部丢弃，因此会并入无参房间。
func normalizeSharedBroadcastWSURL(path string, query url.Values) (string, bool) {
	switch path {
	case "/memory", "/traffic":
		return path, true
	case "/connections":
		if v := query.Get("interval"); v != "" && sharedWSIntervalAllowed[v] {
			return "/connections?interval=" + v, true
		}
		return "/connections", true
	default:
		return "", false
	}
}

type broadcastFrame struct {
	typ  websocket.MessageType
	data []byte
}

type broadcastSubscriber struct {
	ch chan broadcastFrame
}

type wsBroadcastRoom struct {
	h           *Handler
	key         string
	target      Target
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	subs        map[*broadcastSubscriber]struct{}
	lastType    websocket.MessageType
	lastData    []byte
	lastAt      time.Time
	closed      bool
	closeCode   websocket.StatusCode
	closeReason string
}

func newBroadcastRoom(h *Handler, key string, target Target) *wsBroadcastRoom {
	ctx, cancel := context.WithCancel(context.Background())
	return &wsBroadcastRoom{
		h:      h,
		key:    key,
		target: target,
		ctx:    ctx,
		cancel: cancel,
		subs:   make(map[*broadcastSubscriber]struct{}),
	}
}

func (h *Handler) subscribeBroadcastRoom(key string, target Target) (*wsBroadcastRoom, *broadcastSubscriber) {
	h.broadcastMu.Lock()
	room := h.broadcastRooms[key]
	start := false
	if room == nil {
		room = newBroadcastRoom(h, key, target)
		h.broadcastRooms[key] = room
		start = true
	}
	sub := &broadcastSubscriber{ch: make(chan broadcastFrame, broadcastSubscriberBuffer)}
	room.mu.Lock()
	room.subs[sub] = struct{}{}
	// 526: 新订阅者若距离最近一帧不超过 2 秒，立即补发该帧。
	if len(room.lastData) > 0 && !room.lastAt.IsZero() && time.Since(room.lastAt) <= broadcastRecentFrameWindow {
		frame := broadcastFrame{typ: room.lastType, data: append([]byte(nil), room.lastData...)}
		sub.ch <- frame
	}
	room.mu.Unlock()
	h.broadcastMu.Unlock()
	if start {
		go room.run()
	}
	return room, sub
}

func (h *Handler) unsubscribeBroadcastRoom(room *wsBroadcastRoom, sub *broadcastSubscriber) {
	if room == nil || sub == nil {
		return
	}
	h.broadcastMu.Lock()
	room.mu.Lock()
	if _, ok := room.subs[sub]; ok {
		delete(room.subs, sub)
	}
	if len(room.subs) == 0 && !room.closed {
		room.closed = true
		room.lastData = nil
		room.lastAt = time.Time{}
		room.cancel()
		if h.broadcastRooms[room.key] == room {
			delete(h.broadcastRooms, room.key)
		}
	}
	room.mu.Unlock()
	h.broadcastMu.Unlock()
}

func (r *wsBroadcastRoom) closeFromUpstream(code websocket.StatusCode, reason string) {
	r.h.broadcastMu.Lock()
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		r.closeCode = code
		r.closeReason = reason
		r.lastData = nil
		r.lastAt = time.Time{}
		for sub := range r.subs {
			close(sub.ch)
		}
		r.cancel()
		if r.h.broadcastRooms[r.key] == r {
			delete(r.h.broadcastRooms, r.key)
		}
	}
	r.mu.Unlock()
	r.h.broadcastMu.Unlock()
}

func (r *wsBroadcastRoom) closeInfo() (websocket.StatusCode, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeCode, r.closeReason
}

func (r *wsBroadcastRoom) broadcast(typ websocket.MessageType, data []byte) {
	copied := append([]byte(nil), data...)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.lastType = typ
	r.lastData = copied
	r.lastAt = time.Now()
	for sub := range r.subs {
		select {
		case sub.ch <- broadcastFrame{typ: typ, data: copied}:
		default: // 慢客户端不阻塞房间内其他订阅者，丢弃积压帧
		}
	}
	r.mu.Unlock()
}

func (r *wsBroadcastRoom) dialURL() string {
	u, err := url.Parse(r.key)
	if err != nil {
		return ""
	}
	u.Scheme = "ws"
	u.Host = r.target.Addr
	if r.target.Secret != "" {
		q := u.Query()
		q.Set("token", r.target.Secret)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (r *wsBroadcastRoom) logURL() string {
	u := "ws://" + r.target.Addr + r.key
	if r.target.Secret != "" {
		if strings.Contains(u, "?") {
			u += "&token=[REDACTED]"
		} else {
			u += "?token=[REDACTED]"
		}
	}
	return u
}

func redactSecret(value, secret string) string {
	if secret == "" {
		return value
	}
	value = strings.ReplaceAll(value, url.QueryEscape(secret), "[REDACTED]")
	value = strings.ReplaceAll(value, secret, "[REDACTED]")
	return value
}

func (r *wsBroadcastRoom) run() {
	dialed := false
	defer func() {
		if dialed {
			r.closeFromUpstream(websocket.StatusGoingAway, "upstream closed")
		} else {
			r.closeFromUpstream(websocket.StatusInternalError, "upstream unavailable")
		}
	}()
	ctx := r.ctx
	u := r.dialURL()
	header := http.Header{}
	header.Set("Origin", "http://"+r.target.Addr)
	if r.target.Secret != "" {
		header.Set("Authorization", "Bearer "+r.target.Secret)
	}
	conn, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: r.h.transport},
		HTTPHeader: header,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[controller-ws] upstream dial failed (%s): %s", r.logURL(), redactSecret(err.Error(), r.target.Secret))
		}
		return
	}
	dialed = true
	defer conn.CloseNow()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("[controller-ws] upstream read closed (%s): %s", r.logURL(), redactSecret(err.Error(), r.target.Secret))
			}
			return
		}
		r.broadcast(typ, data)
	}
}

func (h *Handler) serveSharedBroadcastWS(w http.ResponseWriter, req *http.Request, target Target, key string) {
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(broadcastReadLimit)

	room, sub := h.subscribeBroadcastRoom(key, target)
	defer h.unsubscribeBroadcastRoom(room, sub)

	// 客户端不发业务消息；CloseRead 负责处理 ping/pong/close 并在客户端断开时取消。
	readCtx := c.CloseRead(context.Background())
	for {
		select {
		case <-readCtx.Done():
			return
		case frame, ok := <-sub.ch:
			if !ok {
				code, reason := room.closeInfo()
				_ = c.Close(code, reason)
				return
			}
			wctx, cancel := context.WithTimeout(context.Background(), broadcastWriteTimeout)
			err := c.Write(wctx, frame.typ, frame.data)
			cancel()
			if err != nil {
				return
			}
		}
	}
}
