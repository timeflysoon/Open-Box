package clashapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/openbox"
	"github.com/sagernet/sing-box/common/trafficcontrol"
	"github.com/sagernet/sing-box/common/urltest"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/common/ntp"

	"github.com/go-chi/render"
)

const (
	wanProbeDefaultURL       = "http://www.gstatic.com/generate_204"
	wanProbeDefaultTimeoutMs = 5000
	wanProbeMaxTimeoutMs     = 10000
	wanProbeMaxBodyBytes     = 4096

	wanErrClassDNS         = "dns"
	wanErrClassTimeout     = "timeout"
	wanErrClassRefused     = "refused"
	wanErrClassTLS         = "tls"
	wanErrClassStatus      = "status"
	wanErrClassWanOffline  = "wan_offline"
	wanErrClassUnsupported = "unsupported"
)

type openboxWanExitResetter interface {
	ResetWANExit(ctx context.Context) error
}

type openboxWanExitsRequest struct {
	Exits            map[string]openbox.WanExitTarget `json:"exits"`
	ResetOfflineTags []string                         `json:"resetOfflineTags,omitempty"`
}

type openboxWanExitsResponse struct {
	Updated int      `json:"updated"`
	Evicted []string `json:"evicted"`
	Ms      int64    `json:"ms"`
}

type openboxWanProbeRequest struct {
	Tag         string `json:"tag"`
	Mark        uint32 `json:"mark"`
	OfflineMark uint32 `json:"offlineMark,omitempty"`
	IPv4Only    bool   `json:"ipv4Only"`
	URL         string `json:"url"`
	TimeoutMs   int    `json:"timeoutMs"`
	Expected    string `json:"expected"`
	Priority    string `json:"priority,omitempty"`
}

type openboxWanProbeResponse struct {
	OK         bool   `json:"ok"`
	DelayMs    int64  `json:"delayMs"`
	ErrorClass string `json:"errorClass"`
	Error      string `json:"error"`
}

type wanProbeStatusError struct {
	code int
}

func (e *wanProbeStatusError) Error() string {
	return fmt.Sprintf("unexpected status %d", e.code)
}

var openboxWanExitsAccess sync.Mutex

// One independent transport per active candidate probe, never registered as
// a live outbound. Admission and cleanup are bounded by the global pacer.
type wanProbeFactory interface {
	OpenboxWANProbe(ctx context.Context, router adapter.Router, live adapter.Outbound) (adapter.Outbound, error)
}

type wanOfflineProbeEndpoint interface {
	ProbeOfflineWAN(offlineMark uint32, target openbox.WanExitTarget, test func() error) error
}

func openboxUpdateWanExits(server *Server) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var request openboxWanExitsRequest
		if err := render.DecodeJSON(r.Body, &request); err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, render.M{"message": "invalid request body: " + err.Error()})
			return
		}
		normalized := make(map[string]openbox.WanExitTarget, len(request.Exits))
		for tag, target := range request.Exits {
			if strings.TrimSpace(tag) == "" {
				render.Status(r, http.StatusBadRequest)
				render.JSON(w, r, render.M{"message": "empty outbound tag"})
				return
			}
			if target.Mark == 0 {
				continue
			}
			if !openbox.ValidateManagedWanMark(target.Mark) {
				render.Status(r, http.StatusBadRequest)
				render.JSON(w, r, render.M{"message": fmt.Sprintf("invalid managed wan mark 0x%08x for tag %s", target.Mark, tag)})
				return
			}
			normalized[tag] = target
		}

		openboxWanExitsAccess.Lock()
		defer openboxWanExitsAccess.Unlock()

		startedAt := time.Now()
		changedTags := openbox.SwapWanExits(normalized)

		evictedSet := make(map[string]struct{}, len(changedTags)+len(request.ResetOfflineTags))
		baseCtx := server.ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}

		// Evict persistent transports and cached UDP relays for changed tags.
		if len(changedTags) > 0 {
			udpTagSet := make(map[string]struct{}, len(changedTags))
			for _, tag := range changedTags {
				udpTagSet[tag] = struct{}{}
				if server.outbound != nil {
					if outbound, loaded := server.outbound.Outbound(tag); loaded {
						if err := evictOutboundTransport(baseCtx, outbound); err != nil && server.logger != nil {
							server.logger.Warn("open-box: wan-exit evict ", tag, ": ", err)
						}
						evictedSet[tag] = struct{}{}
					}
				}
			}
			for _, closedTag := range closeTrackedConnections(server.trafficManager, udpTagSet, true) {
				evictedSet[closedTag] = struct{}{}
			}
		}

		// Close dead active connections (TCP + UDP + flow) and evict transports for offline tags.
		if len(request.ResetOfflineTags) > 0 {
			offlineTagSet := make(map[string]struct{}, len(request.ResetOfflineTags))
			for _, tag := range request.ResetOfflineTags {
				if tag == "" {
					continue
				}
				offlineTagSet[tag] = struct{}{}
				if _, alreadyEvicted := evictedSet[tag]; !alreadyEvicted && server.outbound != nil {
					if outbound, loaded := server.outbound.Outbound(tag); loaded {
						if err := evictOutboundTransport(baseCtx, outbound); err != nil && server.logger != nil {
							server.logger.Warn("open-box: wan-exit reset offline ", tag, ": ", err)
						}
						evictedSet[tag] = struct{}{}
					}
				}
			}
			for _, closedTag := range closeTrackedConnections(server.trafficManager, offlineTagSet, false) {
				evictedSet[closedTag] = struct{}{}
			}
		}

		evicted := make([]string, 0, len(evictedSet))
		for tag := range evictedSet {
			evicted = append(evicted, tag)
		}
		sort.Strings(evicted)

		w.Header().Set("Cache-Control", "no-store")
		render.JSON(w, r, openboxWanExitsResponse{
			Updated: len(normalized),
			Evicted: evicted,
			Ms:      time.Since(startedAt).Milliseconds(),
		})
	}
}

func evictOutboundTransport(ctx context.Context, outbound adapter.Outbound) error {
	if outbound == nil {
		return nil
	}
	if resetter, ok := outbound.(openboxWanExitResetter); ok {
		return resetter.ResetWANExit(ctx)
	}
	if listener, ok := outbound.(adapter.InterfaceUpdateListener); ok {
		listener.InterfaceUpdated(ctx)
		return nil
	}
	if keeper, ok := outbound.(adapter.IdleConnectionKeeper); ok {
		keeper.CloseIdleConnections()
	}
	return nil
}

func closeTrackedConnections(trafficManager *trafficcontrol.Manager, tags map[string]struct{}, udpOnly bool) []string {
	if trafficManager == nil || len(tags) == 0 {
		return nil
	}
	var matchedTags []string
	var trackers []trafficcontrol.Tracker
	seenMatched := make(map[string]struct{})
	for _, meta := range trafficManager.Connections() {
		if meta == nil {
			continue
		}
		if udpOnly && !strings.EqualFold(meta.Metadata.Network, N.NetworkUDP) {
			continue
		}
		matchedTag := ""
		if _, ok := tags[meta.Outbound]; ok {
			matchedTag = meta.Outbound
		} else {
			for _, hop := range meta.Chain {
				if _, ok := tags[hop]; ok {
					matchedTag = hop
					break
				}
			}
		}
		if matchedTag == "" {
			continue
		}
		tracker := trafficManager.Connection(meta.ID)
		if tracker != nil {
			trackers = append(trackers, tracker)
		}
		if _, seen := seenMatched[matchedTag]; !seen {
			seenMatched[matchedTag] = struct{}{}
			matchedTags = append(matchedTags, matchedTag)
		}
	}
	openboxCloseTrackers(trackers)
	return matchedTags
}

func openboxWanProbe(server *Server) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var request openboxWanProbeRequest
		if err := render.DecodeJSON(r.Body, &request); err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, render.M{"message": "invalid request body: " + err.Error()})
			return
		}
		request.Tag = strings.TrimSpace(request.Tag)
		if request.Tag == "" {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, render.M{"message": "missing outbound tag"})
			return
		}
		if request.Mark != 0 && !openbox.ValidateManagedWanMark(request.Mark) {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, render.M{"message": fmt.Sprintf("invalid managed wan mark 0x%08x", request.Mark)})
			return
		}
		rawURL := strings.TrimSpace(request.URL)
		if rawURL == "" {
			rawURL = wanProbeDefaultURL
		}
		parsedURL, err := validateWanProbeURL(rawURL)
		if err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, render.M{"message": err.Error()})
			return
		}
		expected, err := urltest.ParseExpectedStatus(request.Expected)
		if err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, render.M{"message": err.Error()})
			return
		}
		priority := urltest.PriorityBackground
		if strings.TrimSpace(request.Priority) != "" {
			var ok bool
			priority, ok = urltest.ParseProbePriority(strings.TrimSpace(request.Priority))
			if !ok {
				render.Status(r, http.StatusBadRequest)
				render.JSON(w, r, render.M{"message": "invalid probe priority"})
				return
			}
		}
		timeoutMs := request.TimeoutMs
		if timeoutMs <= 0 {
			timeoutMs = wanProbeDefaultTimeoutMs
		}
		if timeoutMs > wanProbeMaxTimeoutMs {
			timeoutMs = wanProbeMaxTimeoutMs
		}
		timeout := time.Duration(timeoutMs) * time.Millisecond

		w.Header().Set("Cache-Control", "no-store")

		var outbound adapter.Outbound
		var loaded bool
		if server.outbound != nil {
			outbound, loaded = server.outbound.Outbound(request.Tag)
		}
		if !loaded || outbound == nil {
			render.JSON(w, r, openboxWanProbeResponse{
				OK:         false,
				DelayMs:    0,
				ErrorClass: wanErrClassUnsupported,
				Error:      "outbound not found: " + request.Tag,
			})
			return
		}
		if reason := openboxWanProbeUnsupportedReason(request.Tag, outbound); reason != "" {
			render.JSON(w, r, openboxWanProbeResponse{
				OK:         false,
				DelayMs:    0,
				ErrorClass: wanErrClassUnsupported,
				Error:      reason,
			})
			return
		}

		reqTarget := openbox.WanExitTarget{
			Mark:     request.Mark,
			IPv4Only: request.IPv4Only,
		}
		baseCtx := server.ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}

		var delayMs int64
		probeErr := server.urlTestHistory.PaceStateless(r.Context(), priority, func(slotCtx context.Context) error {
			// Preserve the kernel service registry for TLS, DNS and transport
			// construction while respecting disconnects and the probe deadline.
			probeCtx, cancel := context.WithTimeout(baseCtx, timeout)
			defer cancel()
			stop := context.AfterFunc(slotCtx, cancel)
			defer stop()
			if err := slotCtx.Err(); err != nil {
				return err
			}
			current, ok := server.outbound.Outbound(request.Tag)
			if !ok || current != outbound {
				return context.Canceled
			}
			selected := outbound
			if request.Mark != 0 && outbound.Type() != C.TypeWireGuard {
				factory, ok := server.outbound.(wanProbeFactory)
				if !ok {
					return openbox.ErrWanProbeUnavailable
				}
				probeCtx = openbox.WithWanProbeOverride(probeCtx, request.Tag, reqTarget)
				scope := adapter.NewScope(probeCtx, log.NewNOPFactory().Logger())
				defer scope.Close()
				probe, err := factory.OpenboxWANProbe(scope.Context(), server.router, outbound)
				if err != nil {
					return err
				}
				if probe == nil || probe == outbound {
					return openbox.ErrWanProbeUnavailable
				}
				if lifecycle, ok := probe.(adapter.Lifecycle); ok {
					for _, stage := range adapter.ListStartStages {
						if err := scope.Start("wan-probe", lifecycle, stage); err != nil {
							return err
						}
					}
				} else if closer, ok := probe.(io.Closer); ok {
					scope.Add(closer.Close)
				}
				selected = probe
			}
			test := func() error {
				var err error
				delayMs, err = openboxRunWanProbeHTTP(probeCtx, selected, parsedURL, expected)
				return err
			}
			var runErr error
			if request.Mark != 0 && outbound.Type() == C.TypeWireGuard {
				// A cloned peer would take over the active Noise session.
				ep, ok := outbound.(wanOfflineProbeEndpoint)
				if !ok || !openbox.ValidateManagedWanMark(request.OfflineMark) {
					return openbox.ErrWanProbeUnavailable
				}
				runErr = ep.ProbeOfflineWAN(request.OfflineMark, reqTarget, test)
			} else {
				runErr = test()
			}
			if current, ok := server.outbound.Outbound(request.Tag); !ok || current != outbound {
				return context.Canceled
			}
			return runErr
		})

		if probeErr != nil {
			render.JSON(w, r, openboxWanProbeResponse{
				OK:         false,
				DelayMs:    0,
				ErrorClass: classifyWanProbeError(probeErr),
				Error:      probeErr.Error(),
			})
			return
		}
		render.JSON(w, r, openboxWanProbeResponse{
			OK:         true,
			DelayMs:    delayMs,
			ErrorClass: "",
			Error:      "",
		})
	}
}

func validateWanProbeURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid probe url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported probe url scheme: %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("probe url missing host")
	}
	return u, nil
}

func openboxWanProbeUnsupportedReason(tag string, outbound adapter.Outbound) string {
	if strings.Contains(strings.ToLower(tag), "nut-bridge") {
		return "nut-bridge outbound is not supported for WAN exit management"
	}
	if _, isGroup := outbound.(adapter.OutboundGroup); isGroup {
		return "proxy group is not supported for WAN exit management"
	}
	switch outbound.Type() {
	case C.TypeDirect, C.TypeBlock, C.TypeDNS:
		return "builtin outbound type is not supported for WAN exit management: " + outbound.Type()
	}
	if len(outbound.Dependencies()) > 0 {
		return "detour outbound is not supported for WAN exit management"
	}
	if meta, ok := openbox.GetWanOutboundMeta(tag); ok {
		if meta.HasDetour {
			return "detour outbound is not supported for WAN exit management"
		}
		if meta.LocalOrPriv {
			return "loopback or private server address is not supported for WAN exit management"
		}
	}
	return ""
}

func openboxRunWanProbeHTTP(ctx context.Context, detour N.Dialer, targetURL *url.URL, expected urltest.ExpectedStatus) (int64, error) {
	ctx = log.ContextWithNodeProbe(ctx)
	return openboxRunWanProbeMethod(ctx, detour, targetURL, expected, http.MethodHead)
}

func openboxRunWanProbeMethod(ctx context.Context, detour N.Dialer, targetURL *url.URL, expected urltest.ExpectedStatus, method string) (int64, error) {
	hostname := targetURL.Hostname()
	port := targetURL.Port()
	if port == "" {
		if strings.EqualFold(targetURL.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}

	start := time.Now()
	instance, err := detour.DialContext(ctx, N.NetworkTCP, M.ParseSocksaddrHostPortStr(hostname, port))
	if err != nil {
		return 0, err
	}
	defer instance.Close()

	req, err := http.NewRequestWithContext(ctx, method, targetURL.String(), nil)
	if err != nil {
		return 0, err
	}

	var dialOnce sync.Once
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			var conn net.Conn
			dialOnce.Do(func() {
				conn = instance
			})
			if conn == nil {
				return nil, net.ErrClosed
			}
			return conn, nil
		},
		TLSClientConfig: &tls.Config{
			ServerName: hostname,
			Time:       ntp.TimeFuncFromContext(ctx),
			RootCAs:    adapter.RootPoolFromContext(ctx),
		},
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
	_, _ = io.CopyN(io.Discard, resp.Body, wanProbeMaxBodyBytes)
	_ = resp.Body.Close()

	if method == http.MethodHead && (resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented) {
		_ = instance.Close()
		return openboxRunWanProbeMethod(ctx, detour, targetURL, expected, http.MethodGet)
	}
	if !expected.Match(resp.StatusCode) {
		return 0, &wanProbeStatusError{code: resp.StatusCode}
	}
	delayMs := time.Since(start).Milliseconds()
	if delayMs < 1 {
		delayMs = 1
	}
	return delayMs, nil
}

func classifyWanProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, openbox.ErrWanProbeUnavailable) {
		return wanErrClassUnsupported
	}
	var statusErr *wanProbeStatusError
	if errors.As(err, &statusErr) {
		return wanErrClassStatus
	}
	if errors.Is(err, openbox.ErrWanOffline) || openbox.IsWanOfflineErrno(err) {
		return wanErrClassWanOffline
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "no route to host") ||
		strings.Contains(msg, "network is down") ||
		strings.Contains(msg, "host is unreachable") ||
		strings.Contains(msg, "no ipv4 address") {
		return wanErrClassWanOffline
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return wanErrClassDNS
	}
	if strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "server misbehaving") ||
		strings.Contains(msg, "lookup ") ||
		strings.Contains(msg, "dns:") ||
		strings.Contains(msg, "rcode") ||
		strings.Contains(msg, "nxdomain") ||
		strings.Contains(msg, "servfail") ||
		strings.Contains(msg, "name resolution") ||
		strings.Contains(msg, "empty result") {
		return wanErrClassDNS
	}
	var (
		unknownAuthErr x509.UnknownAuthorityError
		certInvalidErr x509.CertificateInvalidError
		hostErr        x509.HostnameError
		sysRootsErr    x509.SystemRootsError
		recordHdrErr   tls.RecordHeaderError
		alertErr       tls.AlertError
	)
	if errors.As(err, &unknownAuthErr) ||
		errors.As(err, &certInvalidErr) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &sysRootsErr) ||
		errors.As(err, &recordHdrErr) ||
		errors.As(err, &alertErr) ||
		strings.Contains(msg, "tls:") ||
		strings.Contains(msg, "x509:") ||
		strings.Contains(msg, "remote error: tls") ||
		strings.Contains(msg, "bad certificate") ||
		strings.Contains(msg, "certificate") ||
		strings.Contains(msg, "handshake failure") {
		return wanErrClassTLS
	}
	if openbox.IsConnRefusedErrno(err) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "actively refused") {
		return wanErrClassRefused
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, os.ErrDeadlineExceeded) ||
		errors.Is(err, context.Canceled) {
		return wanErrClassTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return wanErrClassTimeout
	}
	if strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "deadline exceeded") {
		return wanErrClassTimeout
	}
	return wanErrClassTimeout
}
