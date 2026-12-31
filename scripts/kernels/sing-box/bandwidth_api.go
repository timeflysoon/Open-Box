package clashapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-chi/render"
	"github.com/sagernet/sing-box/common/urltest"
	"github.com/sagernet/sing-box/log"
	M "github.com/sagernet/sing/common/metadata"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

type bandwidthGroup interface {
	BandwidthMembers() []string
	BandwidthHealthy(string) bool
}

const (
	bandwidthRejectHeader     = "X-OpenBox-Reject-Reason"
	bandwidthRejectNotHealthy = "not_healthy"
	bandwidthRejectProbeBusy  = "probe_busy"
)

func writeBandwidthConflict(w http.ResponseWriter, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(bandwidthRejectHeader, code)
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}{
		Code:  code,
		Error: msg,
	})
}

// Preserve local socket errors even if the transfer failed halfway through
// the sample. The panel accounts for received bytes without penalizing the node.
func writeBandwidthResourceError(w http.ResponseWriter, err error, received int64) bool {
	if !urltest.IsLocalResourceError(err) {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadGateway)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"reason": "resource", "error": err.Error(), "bytes": received,
	})
	return true
}

func bandwidthAllowed(server *Server, tag string, health bool) bool {
	for _, o := range server.outbound.Outbounds() {
		if g, ok := o.(bandwidthGroup); ok && slices.Contains(g.BandwidthMembers(), tag) && (!health || g.BandwidthHealthy(tag)) {
			return true
		}
	}
	if condition, ok := server.urlTestHistory.Bandwidth().Monitoring(tag); ok {
		if !health {
			return true
		}
		sample := server.urlTestHistory.Snapshot([]urltest.ProbeCondition{condition}).Results[0]
		age := time.Now().UnixMilli() - sample.At
		maxAgeMs := max(240*time.Second, server.urlTestHistory.EffectiveFreshWindow(120*time.Second, 0)).Milliseconds()
		return sample.OK != nil && *sample.OK && !sample.Pending && age >= 0 && age <= maxAgeMs &&
			(sample.Confirmation == nil || sample.Confirmation.FailedAt <= sample.At)
	}
	return false
}
func openboxBandwidthUpdate(server *Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Samples          map[string]urltest.BandwidthSample      `json:"samples"`
			Failed           map[string]urltest.BandwidthSample      `json:"failed"`
			Quality          map[string]urltest.ProbeQualityBaseline `json:"quality"`
			QualityCondition *urltest.ProbeCondition                 `json:"qualityCondition"`
			Aliases          map[string]string                       `json:"aliases"`
			Monitoring       []urltest.ProbeCondition                `json:"monitoring"`
			ProbeTimeoutMs   int64                                   `json:"probeTimeoutMs"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&q) != nil || len(q.Samples) > 4096 || len(q.Failed) > 4096 || len(q.Quality) > 4096 || len(q.Aliases) > 4096 || len(q.Monitoring) > 4096 {
			http.Error(w, "invalid samples", 400)
			return
		}
		allowed := make(map[string]bool)
		for _, o := range server.outbound.Outbounds() {
			if g, ok := o.(bandwidthGroup); ok {
				for _, tag := range g.BandwidthMembers() {
					allowed[tag] = true
				}
			}
		}
		for _, c := range q.Monitoring {
			o, ok := server.outbound.Outbound(c.Tag)
			if !ok || slices.Contains([]string{"selector", "urltest", "loadbalance", "direct", "block"}, o.Type()) || len(c.URL) > 4096 || !(strings.HasPrefix(c.URL, "http://") || strings.HasPrefix(c.URL, "https://")) {
				http.Error(w, "invalid monitoring condition", 400)
				return
			}
			allowed[c.Tag] = true
			if _, err := urltest.ParseExpectedStatus(c.Expected); err != nil {
				http.Error(w, "invalid expected status", 400)
				return
			}
		}
		safe := map[string]urltest.BandwidthSample{}
		for tag, s := range q.Samples {
			if !allowed[tag] {
				continue
			}
			if s.Mbps <= 0 || s.Mbps > 1e7 || math.IsNaN(s.Mbps) || math.IsInf(s.Mbps, 0) || s.At <= 0 || s.At > time.Now().Add(time.Minute).UnixMilli() || s.PeriodMs < 3600000 || s.FailCount < 0 || s.FailCount > 100 || s.FailWeight < 0 || s.FailWeight > 100 || math.IsNaN(s.FailWeight) || math.IsInf(s.FailWeight, 0) {
				http.Error(w, "invalid measurement", 400)
				return
			}
			safe[tag] = s
		}
		safeFailed := map[string]urltest.BandwidthSample{}
		for tag, f := range q.Failed {
			if !allowed[tag] {
				continue
			}
			if f.At <= 0 || f.At > time.Now().Add(time.Minute).UnixMilli() || f.PeriodMs < 3600000 {
				http.Error(w, "invalid failed measurement", 400)
				return
			}
			safeFailed[tag] = urltest.BandwidthSample{At: f.At, PeriodMs: f.PeriodMs}
		}
		aliases := map[string]string{}
		for tag, id := range q.Aliases {
			if len(id) == 64 && allowed[tag] {
				aliases[tag] = id
			}
		}
		var safeQuality map[string]urltest.ProbeQualityBaseline
		var qualityCond urltest.ProbeCondition
		if q.Quality != nil {
			safeQuality = make(map[string]urltest.ProbeQualityBaseline, len(q.Quality))
			nowLimit := time.Now().Add(time.Minute).UnixMilli()
			for tag, b := range q.Quality {
				if !allowed[tag] {
					continue
				}
				if b.At <= 0 || b.At > nowLimit ||
					math.IsNaN(b.Delay) || math.IsInf(b.Delay, 0) || b.Delay < 0 || b.Delay > 60000 ||
					math.IsNaN(b.Jitter) || math.IsInf(b.Jitter, 0) || b.Jitter < 0 || b.Jitter > 60000 ||
					math.IsNaN(b.Availability) || math.IsInf(b.Availability, 0) || b.Availability < 0 || b.Availability > 100 ||
					b.Checks < 0 || b.Failures < 0 || b.Failures > b.Checks {
					http.Error(w, "invalid quality measurement", 400)
					return
				}
				safeQuality[tag] = b
			}
			if q.QualityCondition != nil {
				qualityCond.URL = q.QualityCondition.URL
				if q.QualityCondition.Expected != "*" {
					qualityCond.Expected = q.QualityCondition.Expected
				}
			}
		}
		if q.ProbeTimeoutMs >= 1000 && q.ProbeTimeoutMs <= 60000 {
			urltest.SetDefaultProbeTimeout(time.Duration(q.ProbeTimeoutMs) * time.Millisecond)
		}
		server.urlTestHistory.Bandwidth().SetMonitoring(q.Monitoring)
		aliasesChanged := server.urlTestHistory.Bandwidth().SetAliases(aliases)
		samplesChanged := server.urlTestHistory.Bandwidth().Replace(safe)
		failedChanged := server.urlTestHistory.Bandwidth().SetFailed(safeFailed)
		qualityChanged := false
		if safeQuality != nil {
			qualityChanged = server.urlTestHistory.Bandwidth().SetQuality(qualityCond, safeQuality)
		}
		if aliasesChanged || samplesChanged || failedChanged || qualityChanged {
			if samplesChanged || failedChanged {
				server.urlTestHistory.ReconcileBackgroundQueue(time.Now())
			}
			for _, o := range server.outbound.Outbounds() {
				if g, ok := o.(interface{ ReselectBandwidth() }); ok {
					g.ReselectBandwidth()
				}
				if (samplesChanged || failedChanged) && len(safe) > 0 {
					if g, ok := o.(interface{ AccelerateBandwidthProbes() }); ok {
						g.AccelerateBandwidthProbes()
					}
				}
			}
		}
		render.JSON(w, r, map[string]any{"ok": true, "monitoringSupported": true, "endpointsSupported": true, "qualitySupported": true})
	}
}

var bandwidthProbeSlot = make(chan struct{}, 1)

var bandwidthProbeTLSConfig *tls.Config

func resolveBandwidthEndpoint(endpoint, customURL string, maxBytes int64) (string, string, error) {
	switch endpoint {
	case "", "cloudflare":
		if customURL != "" {
			return "", "", errors.New("invalid bandwidth endpoint")
		}
		return "cloudflare", "https://speed.cloudflare.com/__down?bytes=" + strconv.FormatInt(maxBytes, 10), nil
	case "apple":
		if customURL != "" {
			return "", "", errors.New("invalid bandwidth endpoint")
		}
		return "apple", "https://mensura.cdn-apple.com/api/v1/gm/large", nil
	case "cachefly":
		if customURL != "" {
			return "", "", errors.New("invalid bandwidth endpoint")
		}
		return "cachefly", "https://cachefly.cachefly.net/100mb.test", nil
	case "custom":
		parsed, err := validateBandwidthProbeURL(customURL)
		if err != nil {
			return "", "", err
		}
		return "custom", parsed.String(), nil
	default:
		return "", "", errors.New("invalid bandwidth endpoint")
	}
}

func validateBandwidthProbeURL(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > 2048 {
		return nil, errors.New("invalid bandwidth endpoint")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return nil, errors.New("invalid bandwidth endpoint")
		}
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("invalid bandwidth endpoint")
	}
	if p := u.Port(); p != "" {
		portNum, err := strconv.Atoi(p)
		if err != nil || portNum < 1 || portNum > 65535 {
			return nil, errors.New("invalid bandwidth endpoint")
		}
	}
	if strings.Contains(u.Host, "%") {
		return nil, errors.New("invalid bandwidth endpoint")
	}
	if err := validateBandwidthProbeHost(u.Hostname()); err != nil {
		return nil, err
	}
	return u, nil
}

func validateBandwidthProbeHost(rawHost string) error {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if host == "" {
		return errors.New("invalid bandwidth endpoint")
	}
	return nil
}

func isBlockedStaticBandwidthAddr(_ netip.Addr) bool {
	return false
}

func validateBandwidthDialAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return errors.New("invalid bandwidth endpoint")
	}
	return validateBandwidthProbeHost(host)
}

func checkBandwidthProbeTargetDNS(_ context.Context, rawHost string) error {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if host == "" {
		return errors.New("invalid bandwidth endpoint")
	}
	return nil
}

func bandwidthStatusError(code int) string {
	if text := http.StatusText(code); text != "" {
		return fmt.Sprintf("unexpected bandwidth status %d (%s)", code, text)
	}
	return fmt.Sprintf("unexpected bandwidth status %d", code)
}

func isRejectedCustomBandwidthMediaType(mediaType string) bool {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" {
		return true
	}
	if strings.HasPrefix(mediaType, "text/") || strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml") {
		return true
	}
	switch mediaType {
	case "application/json",
		"application/xml",
		"application/xhtml+xml",
		"application/javascript",
		"application/ecmascript",
		"application/x-javascript",
		"application/x-www-form-urlencoded",
		"multipart/form-data",
		"image/svg+xml":
		return true
	}
	return false
}

type bandwidthErrReader struct {
	err error
}

func (r bandwidthErrReader) Read([]byte) (int, error) {
	return 0, r.err
}

func readBandwidthSniff(body io.Reader, limit int) ([]byte, error) {
	buf := make([]byte, limit)
	n := 0
	for n < limit {
		nr, err := body.Read(buf[n:])
		if nr > 0 {
			n += nr
		}
		if err != nil {
			return buf[:n], err
		}
	}
	return buf[:n], nil
}

func openboxBandwidthProbe(server *Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Tag      string   `json:"tag"`
			Tags     []string `json:"tags"`
			MaxBytes int64    `json:"maxBytes"`
			Endpoint string   `json:"endpoint,omitempty"`
			URL      string   `json:"url,omitempty"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&q) != nil || q.MaxBytes < 1000000 || q.MaxBytes > 1024000000 {
			http.Error(w, "invalid probe", 400)
			return
		}
		if len(q.Tags) > 64 {
			http.Error(w, "too many aliases", 400)
			return
		}
		resolvedEndpoint, targetURL, err := resolveBandwidthEndpoint(q.Endpoint, q.URL, q.MaxBytes)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		for _, tag := range q.Tags {
			if bandwidthAllowed(server, tag, true) {
				q.Tag = tag
				break
			}
		}
		if !bandwidthAllowed(server, q.Tag, true) {
			writeBandwidthConflict(w, bandwidthRejectNotHealthy, "node is not healthy in an enabled bandwidth group")
			return
		}
		outbound, ok := server.outbound.Outbound(q.Tag)
		if !ok || outbound.Type() == "urltest" || outbound.Type() == "selector" || outbound.Type() == "loadbalance" || outbound.Type() == "direct" || outbound.Type() == "block" {
			http.Error(w, "real proxy required", 400)
			return
		}
		select {
		case bandwidthProbeSlot <- struct{}{}:
			defer func() { <-bandwidthProbeSlot }()
		default:
			writeBandwidthConflict(w, bandwidthRejectProbeBusy, "bandwidth probe busy")
			return
		}
		ctx, cancel := context.WithTimeout(log.ContextWithNodeProbe(r.Context()), 10*time.Second)
		defer cancel()
		if resolvedEndpoint == "custom" {
			parsedTarget, parseErr := url.Parse(targetURL)
			if parseErr != nil {
				http.Error(w, "invalid bandwidth endpoint", 400)
				return
			}
			if err := checkBandwidthProbeTargetDNS(ctx, parsedTarget.Hostname()); err != nil {
				http.Error(w, err.Error(), 502)
				return
			}
		}
		transport := &http.Transport{
			DisableCompression: true,
			DisableKeepAlives:  true,
			ForceAttemptHTTP2:  false,
			TLSClientConfig:    bandwidthProbeTLSConfig,
			DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
				if err := validateBandwidthDialAddress(a); err != nil {
					return nil, err
				}
				return outbound.DialContext(ctx, n, M.ParseSocksaddr(a))
			},
		}
		defer transport.CloseIdleConnections()
		checkRedirect := func(*http.Request, []*http.Request) error { return fmt.Errorf("redirected bandwidth probe") }
		if resolvedEndpoint == "custom" {
			checkRedirect = func(req *http.Request, via []*http.Request) error {
				if len(via) > 3 {
					return errors.New("too many bandwidth probe redirects")
				}
				if _, err := validateBandwidthProbeURL(req.URL.String()); err != nil {
					return err
				}
				return checkBandwidthProbeTargetDNS(req.Context(), req.URL.Hostname())
			}
		}
		client := &http.Client{Transport: transport, CheckRedirect: checkRedirect}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			http.Error(w, "invalid bandwidth endpoint", 400)
			return
		}
		response, err := client.Do(request)
		if err != nil {
			if !writeBandwidthResourceError(w, err, 0) {
				http.Error(w, err.Error(), 502)
			}
			return
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			http.Error(w, bandwidthStatusError(response.StatusCode), 502)
			return
		}
		rawCT := strings.TrimSpace(response.Header.Get("Content-Type"))
		if resolvedEndpoint != "custom" {
			mediaType, _, parseErr := mime.ParseMediaType(rawCT)
			if parseErr != nil || (mediaType != "application/octet-stream" && mediaType != "binary/octet-stream") {
				if mediaType == "" {
					mediaType = rawCT
				}
				http.Error(w, fmt.Sprintf("unexpected bandwidth content-type %q", mediaType), 502)
				return
			}
		} else if rawCT != "" {
			mediaType, _, parseErr := mime.ParseMediaType(rawCT)
			if parseErr != nil {
				http.Error(w, fmt.Sprintf("unexpected bandwidth content-type %q", rawCT), 502)
				return
			}
			if isRejectedCustomBandwidthMediaType(mediaType) {
				http.Error(w, fmt.Sprintf("unexpected bandwidth content-type %q", mediaType), 502)
				return
			}
		}
		started := time.Now()
		var windowDone atomic.Bool
		timer := time.AfterFunc(5*time.Second, func() {
			windowDone.Store(true)
			cancel()
		})
		defer timer.Stop()
		var body io.Reader = response.Body
		if resolvedEndpoint == "custom" && rawCT == "" {
			sniffBuf, sniffErr := readBandwidthSniff(response.Body, 512)
			if len(sniffBuf) > 0 {
				detected := http.DetectContentType(sniffBuf)
				mediaType, _, _ := mime.ParseMediaType(detected)
				if mediaType == "" {
					mediaType = detected
				}
				if isRejectedCustomBandwidthMediaType(mediaType) {
					http.Error(w, fmt.Sprintf("unexpected bandwidth content-type %q", mediaType), 502)
					return
				}
			}
			if sniffErr != nil {
				if errors.Is(sniffErr, io.EOF) {
					body = bytes.NewReader(sniffBuf)
				} else {
					body = io.MultiReader(bytes.NewReader(sniffBuf), bandwidthErrReader{sniffErr})
				}
			} else {
				body = io.MultiReader(bytes.NewReader(sniffBuf), response.Body)
			}
		}
		n, readErr := readBandwidthBody(body, q.MaxBytes)
		elapsed := time.Since(started).Seconds()
		ctxDone := ctx.Err() != nil
		timer.Stop()
		cancel()
		if writeBandwidthResourceError(w, readErr, n) {
			return
		}
		minBytes := int64(256000)
		if windowDone.Load() {
			minBytes = 1
		}
		if n < minBytes || elapsed < 0.05 || readErr != nil && !ctxDone {
			http.Error(w, "insufficient bandwidth sample", 502)
			return
		}
		lowerBound := n >= q.MaxBytes || (!windowDone.Load() && readErr == nil)
		render.JSON(w, r, map[string]any{
			"mbps":       float64(n) * 8 / elapsed / 1e6,
			"bytes":      n,
			"seconds":    elapsed,
			"at":         time.Now().UnixMilli(),
			"lowerBound": lowerBound,
			"endpoint":   resolvedEndpoint,
			"maxBytes":   q.MaxBytes,
		})
	}
}

func readBandwidthBody(body io.Reader, limit int64) (int64, error) {
	n, err := io.CopyBuffer(io.Discard, io.LimitReader(body, limit), make([]byte, 32*1024))
	// QUIC streams may wrap a normal EOF. io.Copy only recognizes the exact
	// sentinel, so normalize it without hiding truncated bodies or resets.
	if errors.Is(err, io.EOF) {
		return n, nil
	}
	return n, err
}
