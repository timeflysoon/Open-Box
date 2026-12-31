package clashapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type bandwidthEndingReader struct {
	data *bytes.Reader
	err  error
}

func (r *bandwidthEndingReader) Read(p []byte) (int, error) {
	n, err := r.data.Read(p)
	if err == io.EOF || r.data.Len() == 0 {
		return n, r.err
	}
	return n, err
}

func TestOpenBoxBandwidthBodyNormalizesWrappedEOFOnly(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  error
		ok   bool
	}{
		{"normal EOF", io.EOF, true},
		{"QUIC wrapped EOF", fmt.Errorf("QUIC: %w", io.EOF), true},
		{"truncated HTTP body", io.ErrUnexpectedEOF, false},
		{"reset", errors.New("connection reset by peer"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Repeat([]byte{42}, 512000)
			n, err := readBandwidthBody(&bandwidthEndingReader{bytes.NewReader(data), tc.end}, 1000000)
			if n != int64(len(data)) || (err == nil) != tc.ok {
				t.Fatalf("bytes=%d error=%v", n, err)
			}
		})
	}
}

type bandwidthTestManager struct {
	adapter.OutboundManager
	list []adapter.Outbound
}

func (m *bandwidthTestManager) Outbounds() []adapter.Outbound { return m.list }
func (m *bandwidthTestManager) Outbound(tag string) (adapter.Outbound, bool) {
	for _, o := range m.list {
		if o.Tag() == tag {
			return o, true
		}
	}
	return nil, false
}

type bandwidthTestOutbound struct {
	adapter.Outbound
	enabled, healthy bool
	reselects        int
	accelerations    int
	dialFn           func(context.Context, string, M.Socksaddr) (net.Conn, error)
}

func (o *bandwidthTestOutbound) Tag() string  { return "a" }
func (o *bandwidthTestOutbound) Type() string { return "shadowsocks" }
func (o *bandwidthTestOutbound) BandwidthMembers() []string {
	if o.enabled {
		return []string{"a"}
	}
	return nil
}
func (o *bandwidthTestOutbound) BandwidthHealthy(string) bool { return o.healthy }
func (o *bandwidthTestOutbound) ReselectBandwidth()           { o.reselects++ }
func (o *bandwidthTestOutbound) AccelerateBandwidthProbes()   { o.accelerations++ }
func (o *bandwidthTestOutbound) DialContext(ctx context.Context, network string, dst M.Socksaddr) (net.Conn, error) {
	if o.dialFn != nil {
		return o.dialFn(ctx, network, dst)
	}
	panic("unexpected real download")
}
func TestOpenBoxBandwidthProbeRequiresEnabledHealthyGroup(t *testing.T) {
	for _, c := range []struct {
		enabled, healthy bool
		payload          string
		want             int
	}{
		{false, true, `{"tag":"a","maxBytes":64000000}`, 409}, {true, false, `{"tag":"a","maxBytes":64000000}`, 409},
		{true, true, `{"tag":"a","maxBytes":1024000001}`, 400}, {true, true, `{"tag":"a","maxBytes":0}`, 400},
	} {
		o := &bandwidthTestOutbound{enabled: c.enabled, healthy: c.healthy}
		s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: urltest.NewHistoryStorage()}
		w := httptest.NewRecorder()
		openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(c.payload)))
		if w.Code != c.want {
			t.Fatal(w.Code, w.Body.String())
		}
		if c.want == 409 {
			if got := w.Header().Get("X-OpenBox-Reject-Reason"); got != "not_healthy" {
				t.Fatalf("expected X-OpenBox-Reject-Reason=not_healthy, got %q", got)
			}
			if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Fatalf("expected application/json content-type, got %q", ct)
			}
			var body struct {
				Code  string `json:"code"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("invalid 409 json: %v (%s)", err, w.Body.String())
			}
			if body.Code != "not_healthy" || body.Error != "node is not healthy in an enabled bandwidth group" {
				t.Fatalf("unexpected 409 payload: %+v", body)
			}
		}
	}
}

func TestOpenBoxBandwidthProbeBusyReturnsStructured409(t *testing.T) {
	o := &bandwidthTestOutbound{enabled: true, healthy: true}
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: urltest.NewHistoryStorage()}
	bandwidthProbeSlot <- struct{}{}
	defer func() { <-bandwidthProbeSlot }()

	w := httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":64000000}`)))
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 when slot busy, got %d (%s)", w.Code, w.Body.String())
	}
	if got := w.Header().Get("X-OpenBox-Reject-Reason"); got != "probe_busy" {
		t.Fatalf("expected X-OpenBox-Reject-Reason=probe_busy, got %q", got)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("expected application/json content-type, got %q", ct)
	}
	var body struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid 409 json: %v (%s)", err, w.Body.String())
	}
	if body.Code != "probe_busy" || body.Error != "bandwidth probe busy" {
		t.Fatalf("unexpected 409 payload: %+v", body)
	}
}
func TestOpenBoxBandwidthUploadDoesNotCreateClientWeights(t *testing.T) {
	o := &bandwidthTestOutbound{}
	h := urltest.NewHistoryStorage()
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: h}
	payload := `{"samples":{"a":{"mbps":500,"at":1800000000000,"periodMs":7200000}},"aliases":{"a":"` + strings.Repeat("a", 64) + `"}}`
	w := httptest.NewRecorder()
	openboxBandwidthUpdate(s)(w, httptest.NewRequest("PUT", "/", strings.NewReader(payload)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if _, ok := h.Bandwidth().QualityScores(map[string]urltest.ProbeQuality{"a": {Delay: 10}}, time.Now(), &option.NodeScoreWeights{Download: 100}); ok {
		t.Fatal("disabled client accepted a bandwidth weight")
	}
	if scores, ok := h.Bandwidth().QualityScores(map[string]urltest.ProbeQuality{"a": {Delay: 10}}, time.Now(), nil); !ok || scores["a"] != 66 {
		t.Fatalf("disabled client sample altered fixed-denominator score: %v (ok=%v)", scores, ok)
	}
}
func TestOpenBoxBandwidthReadCapIsPerWholeTask(t *testing.T) {
	body := bytes.NewReader(make([]byte, 2000000))
	n, err := readBandwidthBody(body, 1000000)
	if err != nil || n != 1000000 || body.Len() != 1000000 {
		t.Fatal(n, err, body.Len())
	}
	if _, err = io.ReadAll(body); err != nil {
		t.Fatal(err)
	}
}

func TestOpenBoxBandwidthMonitoringRequiresFreshConfirmedHealth(t *testing.T) {
	o := &bandwidthTestOutbound{}
	h := urltest.NewHistoryStorage()
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: h}
	w := httptest.NewRecorder()
	payload := fmt.Sprintf(`{"monitoring":[{"tag":"a","url":"http://test/","expected":"204"}],"samples":{"a":{"mbps":200,"at":%d,"periodMs":172800000}}}`, time.Now().UnixMilli())
	openboxBandwidthUpdate(s)(w, httptest.NewRequest("PUT", "/", strings.NewReader(payload)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "monitoringSupported") {
		t.Fatal(w.Code, w.Body.String())
	}
	if bandwidthAllowed(s, "a", true) {
		t.Fatal("untested node admitted")
	}
	if !bandwidthAllowed(s, "a", false) {
		t.Fatal("monitor not registered")
	}
	expected, _ := urltest.ParseExpectedStatus("204")
	link := urltest.ProbeLink("http://test/", expected)
	h.Probe(context.Background(), "a", link, time.Hour, true, func(context.Context) (uint16, error) { return 20, nil })
	if !bandwidthAllowed(s, "a", true) {
		t.Fatal("healthy monitor rejected")
	}
	h.Probe(context.Background(), "a", link, time.Hour, true, func(context.Context) (uint16, error) { return 0, errors.New("down") })
	if bandwidthAllowed(s, "a", true) {
		t.Fatal("failed/recovering monitor admitted")
	}
	w = httptest.NewRecorder()
	openboxBandwidthUpdate(s)(w, httptest.NewRequest("PUT", "/", strings.NewReader(`{"monitoring":[]}`)))
	if bandwidthAllowed(s, "a", false) {
		t.Fatal("disabled monitor retained")
	}
	w = httptest.NewRecorder()
	openboxBandwidthUpdate(s)(w, httptest.NewRequest("PUT", "/", strings.NewReader(`{"monitoring":[{"tag":"missing","url":"http://test/"}]}`)))
	if w.Code != 400 {
		t.Fatal("nonexistent monitor accepted")
	}
}

func TestOpenBoxProbeDelayAccepts60sTimeoutAndStartAnchoredCadence(t *testing.T) {
	o := &bandwidthTestOutbound{}
	h := urltest.NewHistoryStorage()
	defer h.Close()
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: h}

	reqBad := httptest.NewRequest("GET", "/proxies/a/delay?url=http://test/&timeout=60001&force=false&interval=5000", nil)
	reqBad = reqBad.WithContext(context.WithValue(reqBad.Context(), CtxKeyProxy, adapter.Outbound(o)))
	wBad := httptest.NewRecorder()
	getProxyDelay(s)(wBad, reqBad)
	if wBad.Code != 400 {
		t.Fatalf("expected 400 for timeout > 60000, got %d", wBad.Code)
	}

	// Seed cache so getProxyDelay(force=false) returns 200 without dialing network, proving timeout=45000 passes query parsing.
	h.Probe(context.Background(), "a", "http://test/", time.Minute, true, func(context.Context) (uint16, error) { return 42, nil })
	reqOK := httptest.NewRequest("GET", "/proxies/a/delay?url=http://test/&timeout=45000&force=false&interval=60000", nil)
	reqOK = reqOK.WithContext(context.WithValue(reqOK.Context(), CtxKeyProxy, adapter.Outbound(o)))
	wOK := httptest.NewRecorder()
	getProxyDelay(s)(wOK, reqOK)
	if wOK.Code != 200 {
		t.Fatalf("expected 200 for timeout=45000 (no int16 overflow), got %d %s", wOK.Code, wOK.Body.String())
	}

	// Start-anchored cadence: a fixed-interval caller waking at T0 + interval must not skip probing because completion was delayed.
	calls := 0
	const iv = 120 * time.Millisecond
	r1 := h.Probe(context.Background(), "cadence-node", "http://cadence.test/", iv, false, func(context.Context) (uint16, error) {
		calls++
		time.Sleep(55 * time.Millisecond)
		return 30, nil
	})
	if r1.Err != nil || r1.Reused || calls != 1 {
		t.Fatalf("first cadence probe unexpected: %+v calls=%d", r1, calls)
	}
	// Wait until >= iv since probe start, while completion age is still < iv (~70ms < 120ms).
	time.Sleep(70 * time.Millisecond)
	r2 := h.Probe(context.Background(), "cadence-node", "http://cadence.test/", iv, false, func(context.Context) (uint16, error) {
		calls++
		return 28, nil
	})
	if r2.Err != nil || r2.Reused || calls != 2 {
		t.Fatalf("fixed-interval caller at T0+interval was skipped (2x interval bug): %+v calls=%d", r2, calls)
	}
}

func TestOpenBoxBandwidthUpdateAcceptsAndValidatesFailCount(t *testing.T) {
	o := &bandwidthTestOutbound{enabled: true, healthy: true}
	h := urltest.NewHistoryStorage()
	defer h.Close()
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: h}
	nowMs := time.Now().UnixMilli()

	// Reject negative failCount.
	wBad := httptest.NewRecorder()
	badPayload := fmt.Sprintf(`{"samples":{"a":{"mbps":300,"at":%d,"periodMs":7200000,"failCount":-1}}}`, nowMs)
	openboxBandwidthUpdate(s)(wBad, httptest.NewRequest("PUT", "/", strings.NewReader(badPayload)))
	if wBad.Code != 400 {
		t.Fatalf("expected 400 for negative failCount, got %d %s", wBad.Code, wBad.Body.String())
	}

	// Accept failCount=2 and deduct score accordingly.
	w2 := httptest.NewRecorder()
	okPayload := fmt.Sprintf(`{"samples":{"a":{"mbps":300,"at":%d,"periodMs":7200000,"failCount":2}}}`, nowMs)
	openboxBandwidthUpdate(s)(w2, httptest.NewRequest("PUT", "/", strings.NewReader(okPayload)))
	if w2.Code != 200 {
		t.Fatalf("expected 200 for failCount=2, got %d %s", w2.Code, w2.Body.String())
	}
	scores, ok := h.Bandwidth().QualityScores(map[string]urltest.ProbeQuality{"a": {Delay: 30, Jitter: 2, HasJitter: true}}, time.Now(), nil)
	if !ok || scores["a"] != 82 {
		t.Fatalf("expected penalized score 82 after PUT failCount=2, got %v (ok=%v)", scores, ok)
	}

	// Accept failCount=5 and classify node as download-failed.
	w5 := httptest.NewRecorder()
	fail5Payload := fmt.Sprintf(`{"samples":{"a":{"mbps":300,"at":%d,"periodMs":7200000,"failCount":5}}}`, nowMs)
	openboxBandwidthUpdate(s)(w5, httptest.NewRequest("PUT", "/", strings.NewReader(fail5Payload)))
	if w5.Code != 200 {
		t.Fatalf("expected 200 for failCount=5, got %d %s", w5.Code, w5.Body.String())
	}
	if !h.Bandwidth().IsDownloadFailed("a", time.Now(), nil) {
		t.Fatal("expected failCount=5 sample to be classified as download-failed")
	}

	// Reject negative or >100 failWeight.
	for _, badFW := range []string{"-0.1", "100.5"} {
		wBadFW := httptest.NewRecorder()
		p := fmt.Sprintf(`{"samples":{"a":{"mbps":300,"at":%d,"periodMs":7200000,"failWeight":%s}}}`, nowMs, badFW)
		openboxBandwidthUpdate(s)(wBadFW, httptest.NewRequest("PUT", "/", strings.NewReader(p)))
		if wBadFW.Code != 400 {
			t.Fatalf("expected 400 for failWeight=%s, got %d %s", badFW, wBadFW.Code, wBadFW.Body.String())
		}
	}

	// Accept float failWeight overriding high legacy failCount and trigger AccelerateBandwidthProbes on change only.
	accelBefore := o.accelerations
	wFW := httptest.NewRecorder()
	fwPayload := fmt.Sprintf(`{"samples":{"a":{"mbps":300,"at":%d,"periodMs":7200000,"failCount":8,"failWeight":0.21}}}`, nowMs)
	openboxBandwidthUpdate(s)(wFW, httptest.NewRequest("PUT", "/", strings.NewReader(fwPayload)))
	if wFW.Code != 200 {
		t.Fatalf("expected 200 for failWeight=0.21, got %d %s", wFW.Code, wFW.Body.String())
	}
	if o.accelerations != accelBefore+1 {
		t.Fatalf("expected AccelerateBandwidthProbes to fire once on new sample, got delta=%d", o.accelerations-accelBefore)
	}
	if h.Bandwidth().IsDownloadFailed("a", time.Now(), nil) {
		t.Fatal("decayed failWeight=0.21 was falsely classified as download-failed despite failCount=8")
	}
	scoresFW, okFW := h.Bandwidth().QualityScores(map[string]urltest.ProbeQuality{"a": {Delay: 30, Jitter: 2, HasJitter: true}}, time.Now(), nil)
	if !okFW || scoresFW["a"] != 99 {
		t.Fatalf("expected decayed score 99 for failWeight=0.21, got %v (ok=%v)", scoresFW, okFW)
	}
	// Identical snapshot must not redundantly re-trigger acceleration.
	wDup := httptest.NewRecorder()
	openboxBandwidthUpdate(s)(wDup, httptest.NewRequest("PUT", "/", strings.NewReader(fwPayload)))
	if wDup.Code != 200 || o.accelerations != accelBefore+1 {
		t.Fatalf("identical snapshot re-triggered acceleration: code=%d accel=%d", wDup.Code, o.accelerations)
	}
}

func withBandwidthProbeSeams(t *testing.T, tlsSrv *httptest.Server, _ func(context.Context, string) ([]netip.Addr, error)) {
	t.Helper()
	prevTLS := bandwidthProbeTLSConfig
	if tlsSrv != nil {
		bandwidthProbeTLSConfig = &tls.Config{InsecureSkipVerify: true}
	}
	t.Cleanup(func() {
		bandwidthProbeTLSConfig = prevTLS
	})
}

func writeBandwidthChunked(w http.ResponseWriter, total int, chunk []byte, delay time.Duration) {
	written := 0
	if total > 0 {
		first := min(total, len(chunk))
		if _, err := w.Write(chunk[:first]); err != nil {
			return
		}
		written += first
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	for written < total {
		n := min(total-written, len(chunk))
		if _, err := w.Write(chunk[:n]); err != nil {
			return
		}
		written += n
	}
}

func TestOpenBoxBandwidthUpdateAdvertisesEndpointsSupported(t *testing.T) {
	o := &bandwidthTestOutbound{}
	h := urltest.NewHistoryStorage()
	defer h.Close()
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: h}
	w := httptest.NewRecorder()
	openboxBandwidthUpdate(s)(w, httptest.NewRequest("PUT", "/", strings.NewReader(`{}`)))
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body["ok"] != true || body["monitoringSupported"] != true || body["endpointsSupported"] != true || body["qualitySupported"] != true {
		t.Fatalf("unexpected body: %v", body)
	}

	nowMs := time.Now().UnixMilli()
	validPayload := fmt.Sprintf(`{"monitoring":[{"tag":"a","url":"http://www.gstatic.com/generate_204"}],"qualityCondition":{"url":"http://www.gstatic.com/generate_204","expected":""},"quality":{"a":{"delay":44.5,"jitter":11.6,"hasJitter":true,"availability":64.71354166666667,"checks":768,"failures":271,"at":%d}}}`, nowMs)
	wValid := httptest.NewRecorder()
	openboxBandwidthUpdate(s)(wValid, httptest.NewRequest("PUT", "/", strings.NewReader(validPayload)))
	if wValid.Code != 200 {
		t.Fatalf("valid quality payload failed: %d %s", wValid.Code, wValid.Body.String())
	}
	merged := h.Bandwidth().MergeQuality("a", "http://www.gstatic.com/generate_204", "", urltest.ProbeQuality{Delay: 20}, time.Now())
	if merged.Delay != 44.5 || !merged.HasAvailability || math.Abs(merged.Availability-64.71354166666667) > 1e-6 {
		t.Fatalf("merged quality mismatch: %+v", merged)
	}

	badPayload := fmt.Sprintf(`{"monitoring":[{"tag":"a","url":"http://www.gstatic.com/generate_204"}],"quality":{"a":{"availability":120,"checks":5,"failures":1,"at":%d}}}`, nowMs)
	wBad := httptest.NewRecorder()
	openboxBandwidthUpdate(s)(wBad, httptest.NewRequest("PUT", "/", strings.NewReader(badPayload)))
	if wBad.Code != 400 {
		t.Fatalf("expected 400 for invalid quality, got %d %s", wBad.Code, wBad.Body.String())
	}
}

func TestOpenBoxBandwidthProbePresetsAndEndpoints(t *testing.T) {
	var gotRequests []string
	binaryChunk := bytes.Repeat([]byte{0x00, 0x01, 0x02, 0x03}, 8192)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequests = append(gotRequests, r.Host+r.URL.RequestURI())
		if r.URL.Path == "/api/v1/gm/large" || r.URL.Path == "/100mb.test" {
			w.Header().Set("Content-Type", "binary/octet-stream")
		} else {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
	}))
	defer srv.Close()

	withBandwidthProbeSeams(t, srv, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	o := &bandwidthTestOutbound{
		enabled: true,
		healthy: true,
		dialFn: func(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: urltest.NewHistoryStorage()}

	for _, tc := range []struct {
		name         string
		payload      string
		wantCode     int
		wantEndpoint string
		wantReq      string
	}{
		{"default", `{"tag":"a","maxBytes":1000000}`, 200, "cloudflare", "speed.cloudflare.com/__down?bytes=1000000"},
		{"cloudflare", `{"tag":"a","maxBytes":1000000,"endpoint":"cloudflare"}`, 200, "cloudflare", "speed.cloudflare.com/__down?bytes=1000000"},
		{"apple", `{"tag":"a","maxBytes":1000000,"endpoint":"apple"}`, 200, "apple", "mensura.cdn-apple.com/api/v1/gm/large"},
		{"cachefly", `{"tag":"a","maxBytes":1000000,"endpoint":"cachefly"}`, 200, "cachefly", "cachefly.cachefly.net/100mb.test"},
		{"custom", `{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/probe.bin?v=1"}`, 200, "custom", "speed.example.com/probe.bin?v=1"},
		{"non-custom with url", `{"tag":"a","maxBytes":1000000,"endpoint":"cloudflare","url":"https://speed.example.com/probe.bin"}`, 400, "", ""},
		{"default with url", `{"tag":"a","maxBytes":1000000,"url":"https://speed.example.com/probe.bin"}`, 400, "", ""},
		{"unknown endpoint", `{"tag":"a","maxBytes":1000000,"endpoint":"fast"}`, 400, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotRequests = nil
			w := httptest.NewRecorder()
			openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(tc.payload)))
			if w.Code != tc.wantCode {
				t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
			}
			if tc.wantCode == 400 {
				if !strings.Contains(w.Body.String(), "invalid bandwidth endpoint") {
					t.Fatalf("unexpected 400 body: %q", w.Body.String())
				}
				return
			}
			var res map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if res["endpoint"] != tc.wantEndpoint || int64(res["maxBytes"].(float64)) != 1000000 {
				t.Fatalf("unexpected response fields: %v", res)
			}
			if len(gotRequests) != 1 || gotRequests[0] != tc.wantReq {
				t.Fatalf("got requests %v, want %q", gotRequests, tc.wantReq)
			}
		})
	}
}

func TestOpenBoxBandwidthProbeStatusAndMIME(t *testing.T) {
	binaryChunk := bytes.Repeat([]byte{0x00, 0x01, 0x02, 0x03}, 8192)
	textChunk := bytes.Repeat([]byte("hello world "), 1024)
	var mode string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "403":
			w.WriteHeader(403)
		case "429":
			w.WriteHeader(429)
		case "preset-html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		case "preset-zip":
			w.Header().Set("Content-Type", "application/zip")
			writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		case "custom-zip":
			w.Header().Set("Content-Type", "application/zip")
			writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		case "custom-empty-ct-binary":
			w.Header()["Content-Type"] = nil
			writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		case "custom-empty-ct-html":
			w.Header()["Content-Type"] = nil
			_, _ = w.Write([]byte("<html><body>blocked</body></html>"))
		case "custom-empty-ct-text":
			w.Header()["Content-Type"] = nil
			writeBandwidthChunked(w, 1000000, textChunk, 60*time.Millisecond)
		default:
			w.Header().Set("Content-Type", mode)
			writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		}
	}))
	defer srv.Close()

	withBandwidthProbeSeams(t, srv, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	o := &bandwidthTestOutbound{
		enabled: true,
		healthy: true,
		dialFn: func(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: urltest.NewHistoryStorage()}

	mode = "403"
	w := httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000}`)))
	if w.Code != 502 || strings.TrimSpace(w.Body.String()) != "unexpected bandwidth status 403 (Forbidden)" {
		t.Fatalf("403 got %d %q", w.Code, w.Body.String())
	}

	mode = "429"
	w = httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000}`)))
	if w.Code != 502 || strings.TrimSpace(w.Body.String()) != "unexpected bandwidth status 429 (Too Many Requests)" {
		t.Fatalf("429 got %d %q", w.Code, w.Body.String())
	}

	mode = "preset-html"
	w = httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"apple"}`)))
	if w.Code != 502 || strings.TrimSpace(w.Body.String()) != `unexpected bandwidth content-type "text/html"` {
		t.Fatalf("preset html got %d %q", w.Code, w.Body.String())
	}

	mode = "preset-zip"
	w = httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"cachefly"}`)))
	if w.Code != 502 || strings.TrimSpace(w.Body.String()) != `unexpected bandwidth content-type "application/zip"` {
		t.Fatalf("preset zip got %d %q", w.Code, w.Body.String())
	}

	for _, ct := range []string{
		"text/plain",
		"text/html; charset=utf-8",
		"application/json",
		"application/xml",
		"application/xhtml+xml",
		"application/javascript",
		"application/ecmascript",
		"application/x-javascript",
		"application/x-www-form-urlencoded",
		"multipart/form-data",
		"image/svg+xml",
		"application/problem+json",
		"application/atom+xml",
	} {
		mode = ct
		w = httptest.NewRecorder()
		openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/file"}`)))
		if w.Code != 502 || !strings.HasPrefix(w.Body.String(), "unexpected bandwidth content-type ") {
			t.Fatalf("ct=%s got %d %q", ct, w.Code, w.Body.String())
		}
	}

	mode = "custom-zip"
	w = httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/file.zip"}`)))
	if w.Code != 200 {
		t.Fatalf("custom zip got %d %q", w.Code, w.Body.String())
	}

	mode = "custom-empty-ct-html"
	w = httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/file"}`)))
	if w.Code != 502 || strings.TrimSpace(w.Body.String()) != `unexpected bandwidth content-type "text/html"` {
		t.Fatalf("empty ct html got %d %q", w.Code, w.Body.String())
	}

	mode = "custom-empty-ct-text"
	w = httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/file"}`)))
	if w.Code != 502 || strings.TrimSpace(w.Body.String()) != `unexpected bandwidth content-type "text/plain"` {
		t.Fatalf("empty ct text got %d %q", w.Code, w.Body.String())
	}

	mode = "custom-empty-ct-binary"
	w = httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/file"}`)))
	if w.Code != 200 {
		t.Fatalf("empty ct binary got %d %q", w.Code, w.Body.String())
	}
	var res map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if int64(res["bytes"].(float64)) != 1000000 {
		t.Fatalf("sniff dropped bytes: got %v, want 1000000", res["bytes"])
	}
}

func TestOpenBoxBandwidthProbeStaticSSRFAndRedirects(t *testing.T) {
	binaryChunk := bytes.Repeat([]byte{0x00, 0x01, 0x02, 0x03}, 8192)
	var dialCount atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/preset-redir":
			http.Redirect(w, r, "https://speed.cloudflare.com/other", http.StatusFound)
		case "/hop0":
			http.Redirect(w, r, "https://speed.example.com/hop1", http.StatusFound)
		case "/hop1":
			http.Redirect(w, r, "https://speed.example.com/hop2", http.StatusFound)
		case "/hop2":
			http.Redirect(w, r, "https://speed.example.com/hop3", http.StatusFound)
		case "/hop3":
			if r.URL.Query().Get("extra") == "1" {
				http.Redirect(w, r, "https://speed.example.com/hop4", http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		case "/downgrade":
			http.Redirect(w, r, "http://speed.example.com/plain", http.StatusFound)
		case "/redir-private-ip":
			http.Redirect(w, r, "https://127.0.0.1/secret", http.StatusFound)
		case "/redir-private-host":
			http.Redirect(w, r, "https://nas.local/secret", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		}
	}))
	defer srv.Close()

	withBandwidthProbeSeams(t, srv, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	o := &bandwidthTestOutbound{
		enabled: true,
		healthy: true,
		dialFn: func(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
			dialCount.Add(1)
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: urltest.NewHistoryStorage()}

	badURLs := []string{
		"",
		"http://speed.example.com/file",
		"ftp://speed.example.com/file",
		"https://speed.example.com/" + strings.Repeat("a", 2040),
		"https://speed.example.com/a\nb",
		"https://user:pass@speed.example.com/file",
		"https://speed.example.com:0/file",
		"https://speed.example.com:65536/file",
		"https://speed.example.com:/file",
		"https://[fe80::1%25eth0]/file",
	}
	for _, raw := range badURLs {
		dialBefore := dialCount.Load()
		payload, _ := json.Marshal(map[string]any{"tag": "a", "maxBytes": 1000000, "endpoint": "custom", "url": raw})
		w := httptest.NewRecorder()
		openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", bytes.NewReader(payload)))
		if w.Code != 400 || dialCount.Load() != dialBefore {
			t.Fatalf("url=%q expected 400 with no dial, got code=%d dials=%d body=%s", raw, w.Code, dialCount.Load()-dialBefore, w.Body.String())
		}
	}

	// Private/local HTTPS targets are allowed when format and scheme are valid.
	for _, raw := range []string{
		"https://127.0.0.1/file",
		"https://192.168.1.1/file",
		"https://localhost/file",
		"https://nas.local/file",
	} {
		payload, _ := json.Marshal(map[string]any{"tag": "a", "maxBytes": 1000000, "endpoint": "custom", "url": raw})
		w := httptest.NewRecorder()
		openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", bytes.NewReader(payload)))
		if w.Code != 200 {
			t.Fatalf("private/local url=%q expected 200, got code=%d body=%s", raw, w.Code, w.Body.String())
		}
	}

	// Uppercase HTTPS + trailing dot + punycode TLD should pass static check.
	wOK3 := httptest.NewRecorder()
	openboxBandwidthProbe(s)(wOK3, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"HTTPS://speed.example.com/hop0"}`)))
	if wOK3.Code != 200 {
		t.Fatalf("3-hop redirect failed: %d %s", wOK3.Code, wOK3.Body.String())
	}

	// 4 redirects rejected.
	w4 := httptest.NewRecorder()
	openboxBandwidthProbe(s)(w4, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/hop3?extra=1"}`)))
	// Wait: hop3?extra=1 redirects to hop4 (1 hop). Start at hop0 -> hop1 -> hop2 -> hop3? No, test a 4-hop chain explicitly.
	_ = w4
	srv4 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/h0":
			http.Redirect(w, r, "https://speed.example.com/h1", http.StatusFound)
		case "/h1":
			http.Redirect(w, r, "https://speed.example.com/h2", http.StatusFound)
		case "/h2":
			http.Redirect(w, r, "https://speed.example.com/h3", http.StatusFound)
		case "/h3":
			http.Redirect(w, r, "https://speed.example.com/h4", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		}
	}))
	defer srv4.Close()
	o.dialFn = func(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv4.Listener.Addr().String())
	}
	w4 = httptest.NewRecorder()
	openboxBandwidthProbe(s)(w4, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/h0"}`)))
	if w4.Code != 502 {
		t.Fatalf("expected 502 on 4 redirects, got %d %s", w4.Code, w4.Body.String())
	}

	// Switch back to srv for downgrade / private redirects / preset 0-redirect.
	o.dialFn = func(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	wDown := httptest.NewRecorder()
	openboxBandwidthProbe(s)(wDown, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/downgrade"}`)))
	if wDown.Code != 502 || !strings.Contains(wDown.Body.String(), "invalid bandwidth endpoint") {
		t.Fatalf("downgrade expected 502 containing %q, got %d %q", "invalid bandwidth endpoint", wDown.Code, wDown.Body.String())
	}
	for _, tc := range []struct {
		name string
		url  string
	}{
		{"redir-private-ip", "https://speed.example.com/redir-private-ip"},
		{"redir-private-host", "https://speed.example.com/redir-private-host"},
	} {
		wR := httptest.NewRecorder()
		payload, _ := json.Marshal(map[string]any{"tag": "a", "maxBytes": 1000000, "endpoint": "custom", "url": tc.url})
		openboxBandwidthProbe(s)(wR, httptest.NewRequest("POST", "/", bytes.NewReader(payload)))
		if wR.Code != 200 {
			t.Fatalf("%s expected 200, got %d %q", tc.name, wR.Code, wR.Body.String())
		}
	}

	// Built-in preset refuses even 1 redirect.
	srvPresetRedir := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://speed.cloudflare.com/other", http.StatusFound)
	}))
	defer srvPresetRedir.Close()
	o.dialFn = func(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srvPresetRedir.Listener.Addr().String())
	}
	wP := httptest.NewRecorder()
	openboxBandwidthProbe(s)(wP, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"apple"}`)))
	if wP.Code != 502 || !strings.Contains(wP.Body.String(), "redirected bandwidth probe") {
		t.Fatalf("preset redirect expected 502, got %d %q", wP.Code, wP.Body.String())
	}
}

func TestOpenBoxBandwidthProbeDNSValidation(t *testing.T) {
	binaryChunk := bytes.Repeat([]byte{0x00, 0x01, 0x02, 0x03}, 8192)
	var dialCount atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redir-rebind" {
			http.Redirect(w, r, "https://rebind.example.com/file", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
	}))
	defer srv.Close()

	var lookupFn func(context.Context, string) ([]netip.Addr, error)
	withBandwidthProbeSeams(t, srv, func(ctx context.Context, host string) ([]netip.Addr, error) {
		return lookupFn(ctx, host)
	})
	o := &bandwidthTestOutbound{
		enabled: true,
		healthy: true,
		dialFn: func(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
			dialCount.Add(1)
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: urltest.NewHistoryStorage()}

	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "0.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "100.64.0.1", "::1", "::", "fe80::1", "::ffff:192.168.1.1"} {
		lookupFn = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(ip)}, nil
		}
		w := httptest.NewRecorder()
		openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/file"}`)))
		if w.Code != 200 {
			t.Fatalf("ip=%s expected 200 without private IP blocking, got code=%d body=%q", ip, w.Code, w.Body.String())
		}
	}

	// FakeIP and DNS timeout/NXDOMAIN must be allowed.
	for _, tc := range []struct {
		name string
		fn   func(context.Context, string) ([]netip.Addr, error)
	}{
		{"fakeip-v4", func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("198.18.0.42")}, nil
		}},
		{"fakeip-v6", func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("fc00::42")}, nil
		}},
		{"timeout", func(context.Context, string) ([]netip.Addr, error) {
			return nil, context.DeadlineExceeded
		}},
		{"nxdomain", func(context.Context, string) ([]netip.Addr, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "speed.example.com", IsNotFound: true}
		}},
	} {
		lookupFn = tc.fn
		w := httptest.NewRecorder()
		openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/file"}`)))
		if w.Code != 200 {
			t.Fatalf("%s expected 200, got %d %s", tc.name, w.Code, w.Body.String())
		}
	}

	// Redirect target resolving to private IP is allowed.
	lookupFn = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "rebind.example.com" {
			return []netip.Addr{netip.MustParseAddr("10.0.0.2")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	w := httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"custom","url":"https://speed.example.com/redir-rebind"}`)))
	if w.Code != 200 {
		t.Fatalf("redirect private IP expected 200, got %d %q", w.Code, w.Body.String())
	}
}

func TestOpenBoxBandwidthProbeFixedFileLowerBoundAndCancel(t *testing.T) {
	binaryChunk := bytes.Repeat([]byte{0x00, 0x01, 0x02, 0x03}, 8192)
	streamClosed := make(chan struct{}, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		if r.URL.Path == "/100mb.test" {
			writeBandwidthChunked(w, 500000, binaryChunk, 60*time.Millisecond)
			return
		}
		// Simulate Apple 8 GiB tail: keep streaming until client cancels/closes connection.
		writeBandwidthChunked(w, 1000000, binaryChunk, 60*time.Millisecond)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				select {
				case streamClosed <- struct{}{}:
				default:
				}
				return
			case <-ticker.C:
				if _, err := w.Write(binaryChunk); err != nil {
					select {
					case streamClosed <- struct{}{}:
					default:
					}
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
			}
		}
	}))
	defer srv.Close()

	withBandwidthProbeSeams(t, srv, nil)
	o := &bandwidthTestOutbound{
		enabled: true,
		healthy: true,
		dialFn: func(ctx context.Context, network string, _ M.Socksaddr) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: urltest.NewHistoryStorage()}

	// Fixed smaller file finishing <5s cleanly reports lowerBound=true, endpoint="cachefly", maxBytes=2000000.
	wFixed := httptest.NewRecorder()
	openboxBandwidthProbe(s)(wFixed, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":2000000,"endpoint":"cachefly"}`)))
	if wFixed.Code != 200 {
		t.Fatalf("fixed file failed: %d %s", wFixed.Code, wFixed.Body.String())
	}
	var fixedRes map[string]any
	if err := json.Unmarshal(wFixed.Body.Bytes(), &fixedRes); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if fixedRes["lowerBound"] != true || int64(fixedRes["bytes"].(float64)) != 500000 || fixedRes["endpoint"] != "cachefly" || int64(fixedRes["maxBytes"].(float64)) != 2000000 {
		t.Fatalf("unexpected fixed file response: %v", fixedRes)
	}

	// Infinite tail stream is cancelled immediately after reaching maxBytes.
	wTail := httptest.NewRecorder()
	openboxBandwidthProbe(s)(wTail, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000,"endpoint":"apple"}`)))
	if wTail.Code != 200 {
		t.Fatalf("apple tail failed: %d %s", wTail.Code, wTail.Body.String())
	}
	select {
	case <-streamClosed:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("apple tail stream was not cancelled promptly after readBandwidthBody returned")
	}
}

func TestOpenBoxBandwidthLocalResourceFailure(t *testing.T) {
	check := func(w *httptest.ResponseRecorder, received int64) {
		t.Helper()
		var body struct {
			Reason string
			Error  string
			Bytes  int64
		}
		if w.Code != http.StatusBadGateway || json.Unmarshal(w.Body.Bytes(), &body) != nil ||
			body.Reason != "resource" || body.Error == "" || body.Bytes != received {
			t.Fatalf("unexpected bandwidth failure: %d %s", w.Code, w.Body.String())
		}
	}
	o := &bandwidthTestOutbound{
		enabled: true, healthy: true,
		dialFn: func(context.Context, string, M.Socksaddr) (net.Conn, error) {
			return nil, fmt.Errorf("socket: %w", syscall.EMFILE)
		},
	}
	s := &Server{outbound: &bandwidthTestManager{list: []adapter.Outbound{o}}, urlTestHistory: urltest.NewHistoryStorage()}
	defer s.urlTestHistory.Close()
	w := httptest.NewRecorder()
	openboxBandwidthProbe(s)(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"tag":"a","maxBytes":1000000}`)))
	check(w, 0)

	w = httptest.NewRecorder()
	if writeBandwidthResourceError(w, io.ErrUnexpectedEOF, 10) || writeBandwidthResourceError(w, nil, 10) {
		t.Fatal("ordinary response was classified as local pressure")
	}
	n, err := readBandwidthBody(&bandwidthEndingReader{data: bytes.NewReader([]byte("partial")), err: fmt.Errorf("recv: %w", syscall.ENOBUFS)}, 100)
	if !writeBandwidthResourceError(w, err, n) {
		t.Fatalf("lost local read error: %v", err)
	}
	check(w, 7)
}
