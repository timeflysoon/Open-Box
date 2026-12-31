package route

import (
	"context"
	stdtls "crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/metacubex/chi/render"
	"github.com/metacubex/http"
	"github.com/metacubex/mihomo/common/utils"
	"github.com/metacubex/mihomo/component/ca"
	OB "github.com/metacubex/mihomo/component/openbox"
	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
	mtls "github.com/metacubex/tls"
)

const (
	openboxWanExitsMaxBodyBytes = 2 << 20
	openboxWanProbeMaxBodyBytes = 8192
	openboxWanProbeMaxRespBytes = 4096
	openboxWanProbeDefaultMS    = 5000
	openboxWanProbeMaxMS        = 10000
)

// Overridable hooks for unit tests in hub/route.
var (
	openboxWanProxiesProvider = func() map[string]C.Proxy {
		return tunnel.Tunnel.Proxies()
	}
	openboxWanStatsManager = func() *statistic.Manager {
		return statistic.DefaultManager
	}
)

type openboxWanExitsRequest struct {
	Exits            map[string]OB.WanExitTarget `json:"exits"`
	ResetOfflineTags []string                    `json:"resetOfflineTags"`
}

type openboxWanExitsResponse struct {
	Updated int      `json:"updated"`
	Evicted []string `json:"evicted"`
	Ms      int64    `json:"ms"`
}

type openboxWanProbeRequest struct {
	Tag       string `json:"tag"`
	Mark      uint32 `json:"mark"`
	IPv4Only  bool   `json:"ipv4Only"`
	URL       string `json:"url"`
	TimeoutMs int    `json:"timeoutMs"`
	Expected  string `json:"expected"`
}

type openboxWanProbeResponse struct {
	OK         bool   `json:"ok"`
	DelayMs    int64  `json:"delayMs"`
	ErrorClass string `json:"errorClass"`
	Error      string `json:"error"`
}

var errUnexpectedProbeStatus = errors.New("unexpected probe status")

func openboxWanExitsUpdate() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var req openboxWanExitsRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, openboxWanExitsMaxBodyBytes)).Decode(&req); err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError("invalid wan-exits payload"))
			return
		}
		for tag, target := range req.Exits {
			if strings.TrimSpace(tag) == "" {
				render.Status(r, http.StatusBadRequest)
				render.JSON(w, r, newError("empty proxy tag in exits"))
				return
			}
			if target.Mark != 0 && !OB.ValidateManagedWanMark(target.Mark) {
				render.Status(r, http.StatusBadRequest)
				render.JSON(w, r, newError(fmt.Sprintf("invalid managed wan mark 0x%08x for %s", target.Mark, tag)))
				return
			}
		}

		// Full-replace atomic swap without calling OB.Reset.
		changedTags, activeCount := OB.SwapWanExits(req.Exits)

		changedSet := make(map[string]struct{}, len(changedTags))
		evictSet := make(map[string]struct{}, len(changedTags)+len(req.ResetOfflineTags))
		for _, tag := range changedTags {
			changedSet[tag] = struct{}{}
			evictSet[tag] = struct{}{}
		}
		resetSet := make(map[string]struct{}, len(req.ResetOfflineTags))
		for _, rawTag := range req.ResetOfflineTags {
			tag := strings.TrimSpace(rawTag)
			if tag == "" {
				continue
			}
			resetSet[tag] = struct{}{}
			evictSet[tag] = struct{}{}
		}

		evicted := make([]string, 0, len(evictSet))
		for tag := range evictSet {
			evicted = append(evicted, tag)
		}
		sort.Strings(evicted)

		proxies := openboxWanProxiesProvider()
		for _, tag := range evicted {
			if p := proxies[tag]; p != nil {
				evictProxyTransport(p)
			}
		}

		if len(changedSet) > 0 || len(resetSet) > 0 {
			closeManagedWanConnections(changedSet, resetSet)
		}

		render.JSON(w, r, openboxWanExitsResponse{
			Updated: activeCount,
			Evicted: evicted,
			Ms:      time.Since(start).Milliseconds(),
		})
	}
}

func evictProxyTransport(p C.Proxy) bool {
	if p == nil {
		return false
	}
	if adapter := p.Adapter(); adapter != nil {
		if resetter, ok := adapter.(OB.WanTransportResetter); ok {
			return resetter.ResetOpenBoxTransport()
		}
	}
	if resetter, ok := p.(OB.WanTransportResetter); ok {
		return resetter.ResetOpenBoxTransport()
	}
	return false
}

func closeManagedWanConnections(changedSet, resetSet map[string]struct{}) int {
	mgr := openboxWanStatsManager()
	if mgr == nil {
		return 0
	}
	closed := 0
	mgr.Range(func(conn statistic.Tracker) bool {
		info := conn.Info()
		if info == nil || len(info.Chain) == 0 {
			return true
		}
		if len(resetSet) > 0 && chainContainsAny(info.Chain, resetSet) {
			_ = conn.Close()
			closed++
			return true
		}
		if len(changedSet) > 0 && info.Metadata != nil && info.Metadata.NetWork == C.UDP && chainContainsAny(info.Chain, changedSet) {
			_ = conn.Close()
			closed++
		}
		return true
	})
	return closed
}

func closeProxyUDPConnections(tag string) {
	if tag == "" {
		return
	}
	closeManagedWanConnections(map[string]struct{}{tag: {}}, nil)
}

func chainContainsAny(chain C.Chain, targets map[string]struct{}) bool {
	for _, item := range chain {
		if _, ok := targets[item]; ok {
			return true
		}
	}
	return false
}

func openboxWanProbe() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req openboxWanProbeRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, openboxWanProbeMaxBodyBytes)).Decode(&req); err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError("invalid wan-probe payload"))
			return
		}
		tag := strings.TrimSpace(req.Tag)
		if tag == "" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError("tag is required"))
			return
		}
		if req.Mark != 0 && !OB.ValidateManagedWanMark(req.Mark) {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError(fmt.Sprintf("invalid managed wan mark 0x%08x", req.Mark)))
			return
		}
		rawURL := strings.TrimSpace(req.URL)
		if rawURL == "" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError("url is required"))
			return
		}
		parsedURL, err := url.Parse(rawURL)
		if err != nil || parsedURL.Hostname() == "" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError("invalid url"))
			return
		}
		scheme := strings.ToLower(parsedURL.Scheme)
		if scheme != "http" && scheme != "https" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError("url scheme must be http or https"))
			return
		}

		expectedStatus, err := utils.NewUnsignedRanges[uint16](strings.TrimSpace(req.Expected))
		if err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError("invalid expected status"))
			return
		}

		timeoutMs := req.TimeoutMs
		if timeoutMs <= 0 {
			timeoutMs = openboxWanProbeDefaultMS
		} else if timeoutMs > openboxWanProbeMaxMS {
			timeoutMs = openboxWanProbeMaxMS
		}

		proxies := openboxWanProxiesProvider()
		proxy := proxies[tag]
		if proxy == nil {
			render.JSON(w, r, openboxWanProbeResponse{
				OK:         false,
				ErrorClass: "unsupported",
				Error:      fmt.Sprintf("proxy not found: %s", tag),
			})
			return
		}
		if reason := checkUnsupportedWanProbeProxy(tag, proxy); reason != "" {
			render.JSON(w, r, openboxWanProbeResponse{
				OK:         false,
				ErrorClass: "unsupported",
				Error:      reason,
			})
			return
		}
		if req.Mark != 0 && req.IPv4Only && isLiteralIPv6Endpoint(proxy.Addr()) {
			render.JSON(w, r, openboxWanProbeResponse{
				OK:         false,
				ErrorClass: "wan_offline",
				Error:      "ipv6 literal endpoint cannot use ipv4-only wan",
			})
			return
		}

		if req.Mark != 0 {
			unlockTag, lockErr := OB.LockWanProbeTag(r.Context(), tag)
			if lockErr != nil {
				render.JSON(w, r, openboxWanProbeResponse{
					OK:         false,
					ErrorClass: classifyWanProbeError(lockErr),
					Error:      lockErr.Error(),
				})
				return
			}
			defer unlockTag()
		}

		var (
			delayMs  int64
			probeErr error
		)
		paceErr := OB.PaceStateless(r.Context(), OB.ProbePriorityBackground, func(slotCtx context.Context) error {
			probeCtx, cancel := context.WithTimeout(slotCtx, time.Duration(timeoutMs)*time.Millisecond)
			defer cancel()

			if req.Mark != 0 {
				target := OB.WanExitTarget{Mark: req.Mark, IPv4Only: req.IPv4Only}
				OB.SetTempWanProbeOverride(tag, target)
				evictProxyTransport(proxy)
				closeProxyUDPConnections(tag)
				defer func() {
					OB.ClearTempWanProbeOverride(tag)
					evictProxyTransport(proxy)
					closeProxyUDPConnections(tag)
				}()
				probeCtx = OB.WithWanProbeOverride(probeCtx, tag, target)
			}

			delayMs, probeErr = runStatelessWanHTTPProbe(probeCtx, proxy, rawURL, parsedURL, expectedStatus)
			return nil
		})
		if paceErr != nil {
			render.JSON(w, r, openboxWanProbeResponse{
				OK:         false,
				ErrorClass: classifyWanProbeError(paceErr),
				Error:      paceErr.Error(),
			})
			return
		}
		if probeErr != nil {
			render.JSON(w, r, openboxWanProbeResponse{
				OK:         false,
				ErrorClass: classifyWanProbeError(probeErr),
				Error:      probeErr.Error(),
			})
			return
		}

		render.JSON(w, r, openboxWanProbeResponse{
			OK:      true,
			DelayMs: delayMs,
		})
	}
}

func checkUnsupportedWanProbeProxy(tag string, proxy C.Proxy) string {
	if strings.EqualFold(tag, "nut-bridge") || strings.EqualFold(proxy.Name(), "nut-bridge") {
		return "nut-bridge outbound is unsupported for wan-exit probing"
	}
	switch proxy.Type() {
	case C.Direct, C.Reject, C.RejectDrop, C.Compatible, C.Pass, C.Dns,
		C.Selector, C.Fallback, C.URLTest, C.LoadBalance, C.Relay:
		return fmt.Sprintf("outbound type %s is unsupported for wan-exit probing", proxy.Type().String())
	}
	if strings.TrimSpace(proxy.ProxyInfo().DialerProxy) != "" {
		return "dialer-proxy/detour outbound is unsupported for wan-exit probing"
	}
	if host := extractProxyEndpointHost(proxy.Addr()); host != "" {
		if strings.EqualFold(host, "localhost") {
			return "loopback outbound endpoint is unsupported for wan-exit probing"
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			ip = ip.Unmap()
			if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
				ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
				return "loopback or private/reserved outbound endpoint is unsupported for wan-exit probing"
			}
		}
	}
	return ""
}

func extractProxyEndpointHost(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(addr)
	if err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(addr, "[]")
}

func isLiteralIPv6Endpoint(addr string) bool {
	host := extractProxyEndpointHost(addr)
	if host == "" {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().Is6()
}

func runStatelessWanHTTPProbe(ctx context.Context, proxy C.Proxy, rawURL string, parsedURL *url.URL, expectedStatus utils.IntRanges[uint16]) (int64, error) {
	meta, err := wanProbeURLToMetadata(parsedURL)
	if err != nil {
		return 0, err
	}

	instance, err := proxy.DialContext(ctx, &meta)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = instance.Close()
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return 0, err
	}

	tlsConfig, err := ca.GetTLSConfig(ca.Option{})
	if err != nil {
		return 0, err
	}

	start := time.Now()
	transport := &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return instance, nil
		},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       tlsConfig,
	}
	client := http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	drainAndCloseLimited(resp.Body, openboxWanProbeMaxRespBytes)

	if req.Method == http.MethodHead && (resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented) {
		_ = instance.Close()
		retryConn, dialErr := proxy.DialContext(ctx, &meta)
		if dialErr != nil {
			return 0, dialErr
		}
		defer func() {
			_ = retryConn.Close()
		}()
		retryTransport := transport.Clone()
		retryTransport.DialContext = func(context.Context, string, string) (net.Conn, error) {
			return retryConn, nil
		}
		retryClient := http.Client{
			Transport:     retryTransport,
			CheckRedirect: client.CheckRedirect,
		}
		defer retryClient.CloseIdleConnections()

		getReq := req.Clone(ctx)
		getReq.Method = http.MethodGet
		start = time.Now()
		resp, err = retryClient.Do(getReq)
		if err != nil {
			return 0, err
		}
		drainAndCloseLimited(resp.Body, openboxWanProbeMaxRespBytes)
	}

	if expectedStatus != nil && !expectedStatus.Check(uint16(resp.StatusCode)) {
		return 0, fmt.Errorf("%w: got %d", errUnexpectedProbeStatus, resp.StatusCode)
	}
	delayMs := time.Since(start).Milliseconds()
	if delayMs <= 0 {
		delayMs = 1
	}
	return delayMs, nil
}

func drainAndCloseLimited(rc io.ReadCloser, limit int64) {
	if rc == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, limit))
	_ = rc.Close()
}

func wanProbeURLToMetadata(u *url.URL) (C.Metadata, error) {
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		default:
			return C.Metadata{}, fmt.Errorf("unsupported url scheme: %s", u.Scheme)
		}
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return C.Metadata{}, err
	}
	host := u.Hostname()
	meta := C.Metadata{
		NetWork: C.TCP,
		Type:    C.INNER,
		DstPort: uint16(p),
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		meta.DstIP = ip.Unmap()
	} else {
		meta.Host = host
	}
	return meta, nil
}

func classifyWanProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errUnexpectedProbeStatus) {
		return "status"
	}
	if OB.IsWanOfflineError(err) || errors.Is(err, resolver.ErrIPVersion) {
		return "wan_offline"
	}

	var (
		dnsErr      *net.DNSError
		certInvErr  x509.CertificateInvalidError
		unkAuthErr  x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		sysRootsErr x509.SystemRootsError
		stdRecErr   stdtls.RecordHeaderError
		stdAlertErr stdtls.AlertError
		mRecErr     mtls.RecordHeaderError
		mAlertErr   mtls.AlertError
	)
	if errors.As(err, &certInvErr) || errors.As(err, &unkAuthErr) ||
		errors.As(err, &hostErr) || errors.As(err, &sysRootsErr) ||
		errors.As(err, &stdRecErr) || errors.As(err, &stdAlertErr) ||
		errors.As(err, &mRecErr) || errors.As(err, &mAlertErr) {
		return "tls"
	}
	if errors.As(err, &dnsErr) {
		return "dns"
	}

	msg := strings.ToLower(err.Error())
	if containsAny(msg,
		"tls:", "x509:", "certificate", "remote error: tls",
		"handshake failure", "bad record mac", "reality authentication",
	) {
		return "tls"
	}
	if containsAny(msg,
		"dns resolve failed", "no such host", "server misbehaving",
		"name resolution", "nxdomain", "nodename nor servname",
		"can't resolve ip", "lookup ",
	) {
		return "dns"
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		containsAny(msg, "connection refused", "actively refused", "connection reset by peer") {
		return "refused"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	if containsAny(msg, "timeout", "timed out", "deadline exceeded", "context canceled", "no recent network activity") {
		return "timeout"
	}
	if containsAny(msg, "ip version error") {
		return "wan_offline"
	}
	if containsAny(msg, "unexpected status") {
		return "status"
	}
	return "timeout"
}

func containsAny(s string, needles ...string) bool {
	return slices.ContainsFunc(needles, func(needle string) bool {
		return strings.Contains(s, needle)
	})
}
