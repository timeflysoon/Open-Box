package dns

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mDNS "github.com/miekg/dns"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/log"
	L "github.com/sagernet/sing/common/logger"
)

type openboxCNAMECacheTransport struct {
	fakeDNSTransport
	count     atomic.Int32
	partialAt int32
	rcode     int
	soa       bool
}

func (t *openboxCNAMECacheTransport) Exchange(_ context.Context, request *mDNS.Msg) (*mDNS.Msg, error) {
	count := t.count.Add(1)
	response := new(mDNS.Msg)
	response.SetReply(request)
	response.Rcode = t.rcode
	q := request.Question[0]
	response.Answer = []mDNS.RR{&mDNS.CNAME{Hdr: mDNS.RR_Header{Name: q.Name, Rrtype: mDNS.TypeCNAME, Class: mDNS.ClassINET, Ttl: 30}, Target: "alias.test."}}
	if t.soa {
		response.Ns = []mDNS.RR{&mDNS.SOA{Hdr: mDNS.RR_Header{Name: "test.", Rrtype: mDNS.TypeSOA, Class: mDNS.ClassINET, Ttl: 30}, Ns: "ns.test.", Mbox: "hostmaster.test.", Minttl: 30}}
	} else if count != t.partialAt && q.Qtype != mDNS.TypeCNAME {
		if q.Qtype == mDNS.TypeAAAA {
			response.Answer = append(response.Answer, &mDNS.AAAA{Hdr: mDNS.RR_Header{Name: "alias.test.", Rrtype: mDNS.TypeAAAA, Class: mDNS.ClassINET, Ttl: 30}, AAAA: net.ParseIP("2001:db8::7")})
		} else {
			response.Answer = append(response.Answer, &mDNS.A{Hdr: mDNS.RR_Header{Name: "alias.test.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 30}, A: net.ParseIP("198.51.100.7")})
		}
	}
	return response, nil
}

func (t *openboxCNAMECacheTransport) ExchangeAsync(ctx context.Context, message *mDNS.Msg, callback func(*mDNS.Msg, error)) {
	callback(t.Exchange(ctx, message))
}

func openboxCNAMECacheClient() *Client {
	return NewClient(ClientOptions{Context: context.Background(), Logger: log.NewNOPFactory().Logger()})
}

func TestOpenBoxCNAMEOnlyDoesNotPoisonAddressCache(t *testing.T) {
	for _, typ := range []uint16{mDNS.TypeA, mDNS.TypeAAAA} {
		t.Run(mDNS.TypeToString[typ], func(t *testing.T) {
			client := openboxCNAMECacheClient()
			transport := &openboxCNAMECacheTransport{fakeDNSTransport: fakeDNSTransport{tag: "upstream"}, partialAt: 1}
			request := new(mDNS.Msg)
			request.SetQuestion("device.test.", typ)
			for i := 0; i < 3; i++ {
				response, err := client.Exchange(context.Background(), transport, request, adapter.DNSQueryOptions{}, nil)
				if err != nil {
					t.Fatal(err)
				}
				want := 2
				if i == 0 {
					want = 1
				}
				if len(response.Answer) != want {
					t.Fatalf("query %d: answers=%d, want %d", i, len(response.Answer), want)
				}
				if i == 0 && response.Answer[0].Header().Ttl != 0 {
					t.Fatal("partial address answer remained cacheable by downstream clients")
				}
			}
			if transport.count.Load() != 2 {
				t.Fatalf("upstream queries=%d, want partial+complete then cache hit", transport.count.Load())
			}
		})
	}
}

func TestOpenBoxCNAMECacheKeepsExplicitAliasAndNegativeAnswers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		typ   uint16
		rcode int
		soa   bool
	}{
		{"explicit CNAME", mDNS.TypeCNAME, mDNS.RcodeSuccess, false},
		{"NODATA with SOA", mDNS.TypeA, mDNS.RcodeSuccess, true},
		{"NXDOMAIN with alias", mDNS.TypeA, mDNS.RcodeNameError, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := openboxCNAMECacheClient()
			transport := &openboxCNAMECacheTransport{fakeDNSTransport: fakeDNSTransport{tag: "upstream"}, partialAt: 1, rcode: tc.rcode, soa: tc.soa}
			request := new(mDNS.Msg)
			request.SetQuestion("device.test.", tc.typ)
			for i := 0; i < 2; i++ {
				response, err := client.Exchange(context.Background(), transport, request, adapter.DNSQueryOptions{}, nil)
				if err != nil || response.Rcode != tc.rcode || len(response.Answer) != 1 {
					t.Fatalf("response=%v, error=%v", response, err)
				}
			}
			if transport.count.Load() != 1 {
				t.Fatalf("valid alias/negative answer stopped caching: %d", transport.count.Load())
			}
		})
	}
}

func TestOpenBoxOptimisticRefreshDoesNotReplaceCompleteWithCNAMEOnly(t *testing.T) {
	client := openboxCNAMECacheClient()
	transport := &openboxCNAMECacheTransport{fakeDNSTransport: fakeDNSTransport{tag: "upstream"}, partialAt: 2}
	request := new(mDNS.Msg)
	request.SetQuestion("device.test.", mDNS.TypeA)
	if _, err := client.Exchange(context.Background(), transport, request, adapter.DNSQueryOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	key := client.newCacheKey(transport, request.Question[0], request, adapter.DNSQueryOptions{})
	client.backgroundRefreshDNS(transport, key, request, adapter.DNSQueryOptions{})
	deadline := time.Now().Add(time.Second)
	for {
		_, running := client.backgroundRefresh.Load(key)
		if !running && transport.count.Load() >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("refresh did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	value, loaded := client.cache.Get(key)
	if !loaded || len(value.Answer) != 2 {
		t.Fatalf("complete cache entry replaced by partial response: %v", value)
	}
}

func TestOpenBoxDNSZeroTTLIsNotRaisedByCNAME(t *testing.T) {
	alias := &mDNS.CNAME{Hdr: mDNS.RR_Header{Name: "device.test.", Rrtype: mDNS.TypeCNAME, Class: mDNS.ClassINET, Ttl: 30}, Target: "alias.test."}
	address := &mDNS.A{Hdr: mDNS.RR_Header{Name: "alias.test.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 0}, A: net.ParseIP("198.51.100.7")}
	for _, answer := range [][]mDNS.RR{{alias, address}, {address, alias}} {
		response := &mDNS.Msg{Answer: answer}
		if got := computeTimeToLive(response); got != 0 {
			t.Fatalf("zero TTL became %d", got)
		}
	}
	response := &mDNS.Msg{Answer: []mDNS.RR{alias}, Extra: []mDNS.RR{&mDNS.OPT{Hdr: mDNS.RR_Header{Name: ".", Rrtype: mDNS.TypeOPT, Class: 1232}}}}
	if got := computeTimeToLive(response); got != 30 {
		t.Fatalf("OPT flags were mistaken for TTL: %d", got)
	}
}

func TestOpenBoxDNSCapsExcessiveTTLWithoutRaisingShortTTL(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   uint32
		want uint32
	}{
		{name: "zero", in: 0, want: 0},
		{name: "short_30s", in: 30, want: 30},
		{name: "normal_300s", in: 300, want: 300},
		{name: "cap_boundary_600s", in: openboxMaxDNSCacheTTL, want: openboxMaxDNSCacheTTL},
		{name: "inflated_5603s", in: 5603, want: openboxMaxDNSCacheTTL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &mDNS.A{
				Hdr: mDNS.RR_Header{Name: "hk-node.angeworld.xyz.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: tc.in},
				A:   net.ParseIP("38.47.106.8"),
			}
			msg := &mDNS.Msg{Answer: []mDNS.RR{rec}}
			if got := computeTimeToLive(msg); got != tc.want {
				t.Fatalf("computeTimeToLive(%d) = %d, want %d", tc.in, got, tc.want)
			}
			gotOpt := applyResponseOptions(mDNS.Question{Name: "hk-node.angeworld.xyz.", Qtype: mDNS.TypeA, Qclass: mDNS.ClassINET}, msg, adapter.DNSQueryOptions{})
			if gotOpt != tc.want || msg.Answer[0].Header().Ttl != tc.want {
				t.Fatalf("applyResponseOptions(%d): ttl=%d rr.Ttl=%d, want %d", tc.in, gotOpt, msg.Answer[0].Header().Ttl, tc.want)
			}
		})
	}

	// 1) openboxClampResponseTTL clamps only excessive RRs (> 600s) without raising shorter RRs (300s).
	clampCname := &mDNS.CNAME{Hdr: mDNS.RR_Header{Name: "a.test.", Rrtype: mDNS.TypeCNAME, Class: mDNS.ClassINET, Ttl: 300}, Target: "b.test."}
	clampAddr := &mDNS.A{Hdr: mDNS.RR_Header{Name: "b.test.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 5603}, A: net.ParseIP("38.47.106.8")}
	clampMixed := &mDNS.Msg{Answer: []mDNS.RR{clampCname, clampAddr}}
	openboxClampResponseTTL(clampMixed, openboxMaxDNSCacheTTL)
	if clampCname.Hdr.Ttl != 300 || clampAddr.Hdr.Ttl != openboxMaxDNSCacheTTL {
		t.Fatalf("unexpected clamped RR TTLs: cname=%d addr=%d", clampCname.Hdr.Ttl, clampAddr.Hdr.Ttl)
	}

	// 2) applyResponseOptions computes overall timeToLive = 300 and normalizes all Answer RRs via normalizeTTL(mixed, 300).
	cname := &mDNS.CNAME{Hdr: mDNS.RR_Header{Name: "a.test.", Rrtype: mDNS.TypeCNAME, Class: mDNS.ClassINET, Ttl: 300}, Target: "b.test."}
	addr := &mDNS.A{Hdr: mDNS.RR_Header{Name: "b.test.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 5603}, A: net.ParseIP("38.47.106.8")}
	mixed := &mDNS.Msg{Answer: []mDNS.RR{cname, addr}}
	if got := applyResponseOptions(mDNS.Question{Name: "a.test.", Qtype: mDNS.TypeA, Qclass: mDNS.ClassINET}, mixed, adapter.DNSQueryOptions{}); got != 300 {
		t.Fatalf("mixed TTL got %d, want 300", got)
	}
	if cname.Hdr.Ttl != 300 || addr.Hdr.Ttl != 300 {
		t.Fatalf("unexpected normalized RR TTLs after applyResponseOptions: cname=%d addr=%d", cname.Hdr.Ttl, addr.Hdr.Ttl)
	}
}

type openboxLegacyDNSCache struct {
	adapter.DNSCacheStore
	access sync.Mutex
	raw    []byte
}

func (s *openboxLegacyDNSCache) LoadDNSCache(string, string, uint16) ([]byte, time.Time, bool) {
	s.access.Lock()
	defer s.access.Unlock()
	return append([]byte(nil), s.raw...), time.Now().Add(time.Minute), len(s.raw) > 0
}
func (s *openboxLegacyDNSCache) SaveDNSCacheAsync(_ string, _ string, _ uint16, raw []byte, _ time.Time, _ L.Logger) {
	s.access.Lock()
	defer s.access.Unlock()
	s.raw = append([]byte(nil), raw...)
}

func TestOpenBoxCNAMEOnlyLegacyCacheIsIgnoredWithoutGlobalFlush(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		for _, disableExpire := range []bool{false, true} {
			t.Run(fmt.Sprintf("persistent=%v/disableExpire=%v", persistent, disableExpire), func(t *testing.T) {
				client := openboxCNAMECacheClient()
				client.disableExpire = disableExpire
				transport := &openboxCNAMECacheTransport{fakeDNSTransport: fakeDNSTransport{tag: "upstream"}}
				request := new(mDNS.Msg)
				request.SetQuestion("device.test.", mDNS.TypeA)
				key := client.newCacheKey(transport, request.Question[0], request, adapter.DNSQueryOptions{})
				partial := new(mDNS.Msg)
				partial.SetReply(request)
				partial.Answer = []mDNS.RR{&mDNS.CNAME{Hdr: mDNS.RR_Header{Name: "device.test.", Rrtype: mDNS.TypeCNAME, Class: mDNS.ClassINET, Ttl: 30}, Target: "alias.test."}}
				if persistent {
					raw, err := partial.Pack()
					if err != nil {
						t.Fatal(err)
					}
					client.dnsCache = &openboxLegacyDNSCache{raw: raw}
				} else {
					client.cache.AddWithLifetime(key, partial, time.Minute)
				}
				response, err := client.Exchange(context.Background(), transport, request, adapter.DNSQueryOptions{}, nil)
				if err != nil || len(response.Answer) != 2 || transport.count.Load() != 1 {
					t.Fatalf("legacy partial cache was served: response=%v, error=%v, queries=%d", response, err, transport.count.Load())
				}
			})
		}
	}
}

// Issue #1142 real 58-byte malformed upstream DNS reply captured from gateway/ONT:
// Answer[0] = *dns.OPT (UDPSize=1232), Extra[0] = *dns.A (www.baidu.com., 36.144.42.114).
const openboxIssue1142MisplacedOPTHex = "91db818000010001000000010377777705626169647503636f6d000001000100002904d0000000000000c00c000100010000020b000424902a72"

func openboxUnpackIssue1142MisplacedOPTPacket(t *testing.T, replyID uint16) *mDNS.Msg {
	t.Helper()
	raw, err := hex.DecodeString(openboxIssue1142MisplacedOPTHex)
	if err != nil {
		t.Fatalf("decode issue #1142 hex: %v", err)
	}
	if len(raw) != 58 {
		t.Fatalf("issue #1142 fixture len = %d, want 58", len(raw))
	}
	msg := new(mDNS.Msg)
	if err := msg.Unpack(raw); err != nil {
		t.Fatalf("unpack issue #1142 fixture: %v", err)
	}
	if len(msg.Answer) != 1 || msg.Answer[0].Header().Rrtype != mDNS.TypeOPT {
		t.Fatalf("unexpected unpacked Answer: %+v", msg.Answer)
	}
	if opt, ok := msg.Answer[0].(*mDNS.OPT); !ok || opt.UDPSize() != 1232 {
		t.Fatalf("unexpected unpacked OPT Answer[0]: %+v", msg.Answer[0])
	}
	if len(msg.Extra) != 1 || msg.Extra[0].Header().Rrtype != mDNS.TypeA {
		t.Fatalf("unexpected unpacked Extra: %+v", msg.Extra)
	}
	if aRec, ok := msg.Extra[0].(*mDNS.A); !ok || !aRec.A.Equal(net.ParseIP("36.144.42.114")) {
		t.Fatalf("unexpected unpacked Extra[0] A record: %+v", msg.Extra[0])
	}
	msg.Id = replyID
	return msg
}

type openboxMalformedMockTransport struct {
	fakeDNSTransport
	count       atomic.Int32
	mu          sync.Mutex
	seenEDNS    []bool
	asyncGorun  bool
	handlerFunc func(call int32, req *mDNS.Msg, hasOPT bool) (*mDNS.Msg, error)
}

func (t *openboxMalformedMockTransport) Exchange(_ context.Context, request *mDNS.Msg) (*mDNS.Msg, error) {
	call := t.count.Add(1)
	hasOPT := request != nil && request.IsEdns0() != nil
	t.mu.Lock()
	t.seenEDNS = append(t.seenEDNS, hasOPT)
	t.mu.Unlock()
	return t.handlerFunc(call, request, hasOPT)
}

func (t *openboxMalformedMockTransport) ExchangeAsync(ctx context.Context, message *mDNS.Msg, callback func(*mDNS.Msg, error)) {
	if t.asyncGorun {
		go func() {
			callback(t.Exchange(ctx, message))
		}()
		return
	}
	callback(t.Exchange(ctx, message))
}

func (t *openboxMalformedMockTransport) ednsSnapshot() []bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]bool(nil), t.seenEDNS...)
}

func openboxCallClientExchange(
	t *testing.T,
	client *Client,
	useAsync bool,
	transport adapter.DNSTransport,
	request *mDNS.Msg,
) (*mDNS.Msg, error) {
	t.Helper()
	if !useAsync {
		return client.Exchange(context.Background(), transport, request, adapter.DNSQueryOptions{}, nil)
	}
	type asyncResult struct {
		resp *mDNS.Msg
		err  error
	}
	ch := make(chan asyncResult, 1)
	client.ExchangeAsync(context.Background(), transport, request, adapter.DNSQueryOptions{}, nil, func(response *mDNS.Msg, err error) {
		ch <- asyncResult{resp: response, err: err}
	})
	select {
	case res := <-ch:
		return res.resp, res.err
	case <-time.After(2 * time.Second):
		t.Fatal("ExchangeAsync timed out")
		return nil, nil
	}
}

func openboxCleanBaiduAResponse(request *mDNS.Msg) *mDNS.Msg {
	resp := new(mDNS.Msg)
	resp.SetReply(request)
	resp.Answer = []mDNS.RR{
		&mDNS.CNAME{
			Hdr:    mDNS.RR_Header{Name: "www.baidu.com.", Rrtype: mDNS.TypeCNAME, Class: mDNS.ClassINET, Ttl: 300},
			Target: "www.a.shifen.com.",
		},
		&mDNS.A{
			Hdr: mDNS.RR_Header{Name: "www.a.shifen.com.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 300},
			A:   net.ParseIP("36.144.42.114"),
		},
	}
	return resp
}

func TestOpenBoxIssue1142MisplacedOPTStripsEDNS0AndCachesCleanRetry(t *testing.T) {
	for _, useAsync := range []bool{false, true} {
		modeName := "sync"
		if useAsync {
			modeName = "async"
		}
		t.Run(modeName, func(t *testing.T) {
			client := openboxCNAMECacheClient()
			transport := &openboxMalformedMockTransport{
				fakeDNSTransport: fakeDNSTransport{tag: "ont-1142"},
				asyncGorun:       useAsync,
				handlerFunc: func(_ int32, req *mDNS.Msg, hasOPT bool) (*mDNS.Msg, error) {
					if hasOPT {
						return openboxUnpackIssue1142MisplacedOPTPacket(t, req.Id), nil
					}
					if len(req.Extra) != 0 {
						t.Fatalf("expected stripped retry Extra to be empty, got %+v", req.Extra)
					}
					return openboxCleanBaiduAResponse(req), nil
				},
			}

			req1 := new(mDNS.Msg)
			req1.SetQuestion("www.baidu.com.", mDNS.TypeA)
			req1.SetEdns0(1232, false)

			resp1, err := openboxCallClientExchange(t, client, useAsync, transport, req1)
			if err != nil {
				t.Fatalf("first exchange failed: %v", err)
			}
			if req1.IsEdns0() == nil {
				t.Fatal("caller request EDNS0 OPT record was mutated in place")
			}
			if len(resp1.Answer) != 2 {
				t.Fatalf("expected clean CNAME+A answer (2 RRs), got %+v", resp1.Answer)
			}
			for _, rr := range resp1.Answer {
				if rr.Header().Rrtype == mDNS.TypeOPT {
					t.Fatalf("OPT record leaked into Answer: %+v", resp1.Answer)
				}
			}
			aRec, ok := resp1.Answer[1].(*mDNS.A)
			if !ok || !aRec.A.Equal(net.ParseIP("36.144.42.114")) {
				t.Fatalf("unexpected A answer: %+v", resp1.Answer[1])
			}

			seen := transport.ednsSnapshot()
			if len(seen) != 2 || !seen[0] || seen[1] {
				t.Fatalf("expected exactly 2 upstream hits [EDNS0=true, EDNS0=false], got %v", seen)
			}

			// Repeat query with EDNS0 -> must hit cached clean response with zero new upstream calls.
			req2 := new(mDNS.Msg)
			req2.SetQuestion("www.baidu.com.", mDNS.TypeA)
			req2.SetEdns0(1232, false)
			resp2, err := openboxCallClientExchange(t, client, useAsync, transport, req2)
			if err != nil {
				t.Fatalf("cached exchange failed: %v", err)
			}
			if len(resp2.Answer) != 2 || transport.count.Load() != 2 {
				t.Fatalf("expected cache hit without upstream query: answers=%d count=%d", len(resp2.Answer), transport.count.Load())
			}
		})
	}
}

func TestOpenBoxMalformedDNSResponseFailsWithoutPoisoningCache(t *testing.T) {
	for _, useAsync := range []bool{false, true} {
		modeName := "sync"
		if useAsync {
			modeName = "async"
		}
		for _, shape := range []string{"answer_opt_extra_a", "ns_opt_extra_a", "empty_answer_extra_a", "empty_answer_extra_aaaa"} {
			for _, withEDNS0 := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/edns0=%v", modeName, shape, withEDNS0), func(t *testing.T) {
					client := openboxCNAMECacheClient()
					var stillBroken atomic.Bool
					stillBroken.Store(true)

					qType := mDNS.TypeA
					if shape == "empty_answer_extra_aaaa" {
						qType = mDNS.TypeAAAA
					}

					transport := &openboxMalformedMockTransport{
						fakeDNSTransport: fakeDNSTransport{tag: "broken-upstream"},
						asyncGorun:       useAsync,
						handlerFunc: func(_ int32, req *mDNS.Msg, _ bool) (*mDNS.Msg, error) {
							if stillBroken.Load() {
								switch shape {
								case "answer_opt_extra_a":
									return openboxUnpackIssue1142MisplacedOPTPacket(t, req.Id), nil
								case "ns_opt_extra_a":
									m := new(mDNS.Msg)
									m.SetReply(req)
									m.Ns = []mDNS.RR{&mDNS.OPT{Hdr: mDNS.RR_Header{Name: ".", Rrtype: mDNS.TypeOPT, Class: 1232}}}
									m.Extra = []mDNS.RR{&mDNS.A{Hdr: mDNS.RR_Header{Name: "www.baidu.com.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 600}, A: net.ParseIP("36.144.42.114")}}
									return m, nil
								case "empty_answer_extra_aaaa":
									m := new(mDNS.Msg)
									m.SetReply(req)
									m.Extra = []mDNS.RR{&mDNS.AAAA{Hdr: mDNS.RR_Header{Name: "www.baidu.com.", Rrtype: mDNS.TypeAAAA, Class: mDNS.ClassINET, Ttl: 600}, AAAA: net.ParseIP("2001:db8::114")}}
									return m, nil
								default:
									m := new(mDNS.Msg)
									m.SetReply(req)
									m.Extra = []mDNS.RR{&mDNS.A{Hdr: mDNS.RR_Header{Name: "www.baidu.com.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 600}, A: net.ParseIP("36.144.42.114")}}
									return m, nil
								}
							}
							clean := new(mDNS.Msg)
							clean.SetReply(req)
							if qType == mDNS.TypeAAAA {
								clean.Answer = []mDNS.RR{&mDNS.AAAA{Hdr: mDNS.RR_Header{Name: "www.baidu.com.", Rrtype: mDNS.TypeAAAA, Class: mDNS.ClassINET, Ttl: 120}, AAAA: net.ParseIP("2001:db8::114")}}
							} else {
								clean.Answer = []mDNS.RR{&mDNS.A{Hdr: mDNS.RR_Header{Name: "www.baidu.com.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 120}, A: net.ParseIP("36.144.42.114")}}
							}
							return clean, nil
						},
					}

					buildReq := func() *mDNS.Msg {
						r := new(mDNS.Msg)
						r.SetQuestion("www.baidu.com.", qType)
						if withEDNS0 {
							r.SetEdns0(1232, false)
						}
						return r
					}

					reqFail := buildReq()
					respFail, err := openboxCallClientExchange(t, client, useAsync, transport, reqFail)
					if err == nil || respFail != nil {
						t.Fatalf("expected error on persistent malformed response, got resp=%v err=%v", respFail, err)
					}

					wantHits := int32(1)
					if withEDNS0 {
						wantHits = 2
					}
					if transport.count.Load() != wantHits {
						t.Fatalf("upstream hits = %d, want %d (seenEDNS=%v)", transport.count.Load(), wantHits, transport.ednsSnapshot())
					}
					if withEDNS0 {
						seen := transport.ednsSnapshot()
						if len(seen) != 2 || !seen[0] || seen[1] {
							t.Fatalf("expected [true, false] EDNS0 retry sequence, got %v", seen)
						}
					}

					key := client.newCacheKey(transport, reqFail.Question[0], reqFail, adapter.DNSQueryOptions{})
					if cached, loaded := client.cache.Get(key); loaded {
						t.Fatalf("malformed response poisoned cache: %+v", cached)
					}

					// Upstream recovers -> immediate next query must succeed cleanly.
					stillBroken.Store(false)
					respOK, err := openboxCallClientExchange(t, client, useAsync, transport, buildReq())
					if err != nil || respOK == nil || len(respOK.Answer) != 1 {
						t.Fatalf("post-recovery query failed: resp=%v err=%v", respOK, err)
					}
				})
			}
		}

		t.Run(modeName+"/retry_rcode_error_preserves_fixed_response", func(t *testing.T) {
			client := openboxCNAMECacheClient()
			transport := &openboxMalformedMockTransport{
				fakeDNSTransport: fakeDNSTransport{tag: "rcode-on-retry"},
				asyncGorun:       useAsync,
				handlerFunc: func(_ int32, req *mDNS.Msg, hasOPT bool) (*mDNS.Msg, error) {
					if hasOPT {
						return openboxUnpackIssue1142MisplacedOPTPacket(t, req.Id), nil
					}
					return nil, RcodeError(mDNS.RcodeNameError)
				},
			}
			req := new(mDNS.Msg)
			req.SetQuestion("nx.baidu.com.", mDNS.TypeA)
			req.SetEdns0(1232, false)
			resp, err := openboxCallClientExchange(t, client, useAsync, transport, req)
			if err != nil || resp == nil || resp.Rcode != mDNS.RcodeNameError {
				t.Fatalf("expected NXDOMAIN FixedResponseStatus on retry RcodeError, got resp=%v err=%v", resp, err)
			}
		})
	}
}

func TestOpenBoxMalformedLegacyCacheIsEvictedAndRefetched(t *testing.T) {
	for _, useAsync := range []bool{false, true} {
		modeName := "sync"
		if useAsync {
			modeName = "async"
		}
		for _, shape := range []string{"answer_opt_extra_a", "empty_answer_extra_a"} {
			for _, persistent := range []bool{false, true} {
				for _, disableExpire := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/persistent=%v/disableExpire=%v", modeName, shape, persistent, disableExpire), func(t *testing.T) {
						client := openboxCNAMECacheClient()
						client.disableExpire = disableExpire
						transport := &openboxMalformedMockTransport{
							fakeDNSTransport: fakeDNSTransport{tag: "clean-upstream"},
							asyncGorun:       useAsync,
							handlerFunc: func(_ int32, req *mDNS.Msg, _ bool) (*mDNS.Msg, error) {
								return openboxCleanBaiduAResponse(req), nil
							},
						}

						request := new(mDNS.Msg)
						request.SetQuestion("www.baidu.com.", mDNS.TypeA)
						key := client.newCacheKey(transport, request.Question[0], request, adapter.DNSQueryOptions{})

						var poison *mDNS.Msg
						if shape == "answer_opt_extra_a" {
							poison = openboxUnpackIssue1142MisplacedOPTPacket(t, request.Id)
						} else {
							poison = new(mDNS.Msg)
							poison.SetReply(request)
							poison.Extra = []mDNS.RR{
								&mDNS.A{
									Hdr: mDNS.RR_Header{Name: "www.baidu.com.", Rrtype: mDNS.TypeA, Class: mDNS.ClassINET, Ttl: 600},
									A:   net.ParseIP("36.144.42.114"),
								},
							}
						}

						// Direct defense-in-depth check on applyResponseOptions: never returns positive cache TTL on poison.
						poisonCopy := poison.Copy()
						if ttl := applyResponseOptions(request.Question[0], poisonCopy, adapter.DNSQueryOptions{}); ttl != 0 {
							t.Fatalf("applyResponseOptions returned non-zero TTL %d for malformed response", ttl)
						}

						if persistent {
							raw, err := poison.Pack()
							if err != nil {
								t.Fatalf("pack poisoned msg: %v", err)
							}
							client.dnsCache = &openboxLegacyDNSCache{raw: raw}
						} else {
							client.cache.AddWithLifetime(key, poison, 10*time.Minute)
						}

						resp, err := openboxCallClientExchange(t, client, useAsync, transport, request)
						if err != nil || resp == nil || len(resp.Answer) != 2 || transport.count.Load() != 1 {
							t.Fatalf("poisoned cache was not evicted/refetched: resp=%v err=%v count=%d", resp, err, transport.count.Load())
						}

						// Second query must hit the newly cached valid response without re-querying upstream.
						resp2, err := openboxCallClientExchange(t, client, useAsync, transport, request)
						if err != nil || resp2 == nil || len(resp2.Answer) != 2 || transport.count.Load() != 1 {
							t.Fatalf("clean response after poison eviction did not cache: resp=%v err=%v count=%d", resp2, err, transport.count.Load())
						}
					})
				}
			}
		}
	}
}

func TestOpenBoxValidEDNS0ResponseIsServedAndCachedSingleUpstreamHit(t *testing.T) {
	for _, useAsync := range []bool{false, true} {
		modeName := "sync"
		if useAsync {
			modeName = "async"
		}
		t.Run(modeName+"/positive_a_with_extra_opt", func(t *testing.T) {
			client := openboxCNAMECacheClient()
			transport := &openboxMalformedMockTransport{
				fakeDNSTransport: fakeDNSTransport{tag: "edns0-clean"},
				asyncGorun:       useAsync,
				handlerFunc: func(_ int32, req *mDNS.Msg, hasOPT bool) (*mDNS.Msg, error) {
					if !hasOPT {
						t.Fatal("valid EDNS0 query unexpectedly stripped OPT")
					}
					resp := openboxCleanBaiduAResponse(req)
					resp.SetEdns0(1232, false)
					return resp, nil
				},
			}

			for i := 0; i < 2; i++ {
				req := new(mDNS.Msg)
				req.SetQuestion("www.baidu.com.", mDNS.TypeA)
				req.SetEdns0(1232, false)
				resp, err := openboxCallClientExchange(t, client, useAsync, transport, req)
				if err != nil || resp == nil || len(resp.Answer) != 2 {
					t.Fatalf("iter %d: unexpected response=%v err=%v", i, resp, err)
				}
			}
			if transport.count.Load() != 1 {
				t.Fatalf("expected single upstream hit with cache reuse for valid EDNS0 response, got %d", transport.count.Load())
			}
		})

		t.Run(modeName+"/nodata_soa_with_extra_opt", func(t *testing.T) {
			client := openboxCNAMECacheClient()
			transport := &openboxMalformedMockTransport{
				fakeDNSTransport: fakeDNSTransport{tag: "edns0-nodata"},
				asyncGorun:       useAsync,
				handlerFunc: func(_ int32, req *mDNS.Msg, _ bool) (*mDNS.Msg, error) {
					resp := new(mDNS.Msg)
					resp.SetReply(req)
					resp.Ns = []mDNS.RR{
						&mDNS.SOA{
							Hdr:    mDNS.RR_Header{Name: "baidu.com.", Rrtype: mDNS.TypeSOA, Class: mDNS.ClassINET, Ttl: 60},
							Ns:     "ns.baidu.com.",
							Mbox:   "sa.baidu.com.",
							Minttl: 60,
						},
					}
					resp.SetEdns0(1232, false)
					return resp, nil
				},
			}

			for i := 0; i < 2; i++ {
				req := new(mDNS.Msg)
				req.SetQuestion("www.baidu.com.", mDNS.TypeAAAA)
				req.SetEdns0(1232, false)
				resp, err := openboxCallClientExchange(t, client, useAsync, transport, req)
				if err != nil || resp == nil || len(resp.Answer) != 0 {
					t.Fatalf("iter %d: unexpected NODATA response=%v err=%v", i, resp, err)
				}
			}
			if transport.count.Load() != 1 {
				t.Fatalf("expected NODATA+SOA+EDNS0 response to cache in 1 upstream hit, got %d", transport.count.Load())
			}
		})
	}
}
