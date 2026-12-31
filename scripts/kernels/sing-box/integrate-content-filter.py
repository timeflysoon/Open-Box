#!/usr/bin/env python3
"""Add the optional iOS filter to the prepared source, without a second kernel."""
from pathlib import Path
import sys

src = Path(sys.argv[1])
root = Path(__file__).resolve().parents[2]
engine = root / 'clients/filter'
target = src / 'common/openboxfilter'
target.mkdir(parents=True, exist_ok=True)
for p in engine.glob('*.go'):
    if not p.name.endswith('_test.go'):
        (target / p.name).write_bytes(p.read_bytes())

binding = src / 'experimental/obfilter'
binding.mkdir(parents=True, exist_ok=True)
(binding / 'filter.go').write_text('''package obfilter
import filter "github.com/sagernet/sing-box/common/openboxfilter"
func Install(cert, key, document string) error { return filter.Install(cert,key,document) }
func InstallSelected(cert, key, document, selection string) error { return filter.InstallSelected(cert, key, document, selection) }
func Validate(document string) error { return filter.Validate(document) }
func SetHeadroom(bytes int64) { filter.SetHeadroom(bytes) }
func SetBlockQuic(on bool) { filter.SetBlockQuic(on) }
func Diagnostics() string { return filter.MitmDiagnostics() }
func Active() bool { return filter.MitmActive() }
func Shutdown() { filter.Shutdown() }
func CloseConnections() { filter.CloseConnections() }
''')

route = src / 'route/route.go'
s = route.read_text()
tcp_anchors = (
    'if outboundHandler, isHandler := outbound.(adapter.ConnectionHandler); isHandler && !hasURLTestFallback(chain) {',
    'if outboundHandler, isHandler := outbound.(adapter.ConnectionHandler); isHandler {',
)
tcp_anchor = next((anchor for anchor in tcp_anchors if anchor in s), '')
assert tcp_anchor, 'route.go changed; revisit the TCP filter hook'
for anchor in ('"context"', tcp_anchor,
               'continueResult := adapter.PreMatchResult{Action: adapter.PreMatchContinue}'):
    assert anchor in s, f'route.go changed; revisit the filter hook at {anchor!r}'
s = s.replace('"context"', '"context"\n filter "github.com/sagernet/sing-box/common/openboxfilter"', 1)
s = s.replace(tcp_anchor,
'''if metadata.Inbound != "app-in" && metadata.Inbound != "content-filter-script" {
  host := metadata.Domain
  if host == "" { host = metadata.Destination.Fqdn }
  if host == "" && metadata.Destination.Addr.IsValid() { host = metadata.Destination.Addr.String() }
  if filter.Wants(host,int(metadata.Destination.Port)) &&
     filter.Handle(ctx, &openboxFilterConn{Conn:conn,onClose:onClose}, host, int(metadata.Destination.Port),
       &openboxFilterUpstream{router:r,outbound:outbound,metadata:metadata,conn:conn}) { return nil }
 }
 ''' + tcp_anchor, 1)
# Refuse QUIC to filtered hosts BEFORE the sniffed packets are cached and the
# flow is tracked, releasing the sniff buffers like the reject action does.
# The caller closes only the conn it passed in: refusing after the tracker had
# wrapped it left every refused flow in the connection tracker with its
# buffers (11.6 MiB after 1,674 refusals in four hours on an iPhone, until the
# filter ran out of memory and Zhihu lists failed to load; 2026-10-22).
quic_anchors = (
'''	for _, buffer := range slices.Backward(packetBuffers) {
		conn = bufio.NewCachedPacketConn(conn, buffer.Buffer, buffer.Destination)''',
'''	for _, buffer := range packetBuffers {
		conn = bufio.NewCachedPacketConn(conn, buffer.Buffer, buffer.Destination)''',
)
quic_anchor = next((anchor for anchor in quic_anchors if s.count(anchor) == 1), '')
assert quic_anchor, 'routePacketConnection changed; revisit the QUIC refusal'
s = s.replace(quic_anchor, '''	if metadata.Destination.Port == 443 && metadata.Inbound != "app-in" {
		host := metadata.Domain
		if host == "" { host = metadata.Destination.Fqdn }
		if host == "" && metadata.Destination.Addr.IsValid() { host = metadata.Destination.Addr.String() }
		if filter.BlockQUIC(host) {
			N.ReleaseMultiPacketBuffer(packetBuffers)
			return &R.RejectedError{Cause: E.New("QUIC refused for a filtered host")}
		}
	}
''' + quic_anchor, 1)
s = s.replace('continueResult := adapter.PreMatchResult{Action: adapter.PreMatchContinue}',
'''continueResult := adapter.PreMatchResult{Action: adapter.PreMatchContinue}
 host := metadata.Domain
 if host == "" { host = metadata.Destination.Fqdn }
 if metadata.Inbound != "app-in" && metadata.Inbound != "content-filter-script" &&
    filter.NeedsInspect(host,int(metadata.Destination.Port)) { return continueResult }''', 1)
route.write_text(s)

(src / 'route/openbox_content_filter.go').write_text('''package route
import (
 "context"
 "net"
 "sync"
 "github.com/sagernet/sing-box/adapter"
 "github.com/sagernet/sing-box/common/dialer"
 "github.com/sagernet/sing/common"
 filter "github.com/sagernet/sing-box/common/openboxfilter"
 M "github.com/sagernet/sing/common/metadata"
 N "github.com/sagernet/sing/common/network"
)
type openboxFilterRouter interface { RouteConnectionEx(context.Context, net.Conn, adapter.InboundContext, N.CloseHandlerFunc) }
type openboxFilterUpstream struct { router openboxFilterRouter; outbound adapter.Outbound; metadata adapter.InboundContext; conn net.Conn }
func (u *openboxFilterUpstream) DialContext(ctx context.Context,m *filter.Metadata)(net.Conn,error) {
 metadata := u.metadata
 ctx = adapter.WithContext(ctx,&metadata)
 upstream := urlTestFallbackDialer(u.outbound,metadata.OutboundChain)
 if fallback,ok := upstream.(*fallbackDialer);ok {ctx=fallback.fallbackContext(ctx)}
 var conn net.Conn
 var err error
 if parallelDialer,isParallel := upstream.(dialer.ParallelNetworkDialer);isParallel {
  conn,err = parallelDialer.DialParallelNetwork(ctx,N.NetworkTCP,metadata.Destination,metadata.DestinationAddresses,metadata.NetworkStrategy,metadata.FallbackDelay)
 } else if len(metadata.DestinationAddresses) > 0 {
  conn,err = N.DialSerial(ctx,upstream,N.NetworkTCP,metadata.Destination,metadata.DestinationAddresses)
 } else { conn,err = upstream.DialContext(ctx,N.NetworkTCP,metadata.Destination) }
 if err == nil && u.conn != nil {
  if tracker,ok := common.Cast[interface{SetOutboundChain([]adapter.Outbound)}](u.conn);ok {tracker.SetOutboundChain(metadata.OutboundChain)}
 }
 return conn,err
}
func (u *openboxFilterUpstream) ScriptDialContext(ctx context.Context,network,address string)(net.Conn,error) {
 app,upstream := net.Pipe()
 meta := adapter.InboundContext{Inbound:"content-filter-script",Network:N.NetworkTCP,Destination:M.ParseSocksaddr(address)}
 meta.Domain = meta.Destination.Fqdn
 stop := context.AfterFunc(ctx,func(){ _=app.Close();_=upstream.Close() })
 go u.router.RouteConnectionEx(ctx,upstream,meta,func(error){stop();_=app.Close();_=upstream.Close()})
 return app,nil
}
type openboxFilterConn struct { net.Conn; once sync.Once; onClose N.CloseHandlerFunc }
func (c *openboxFilterConn) Close() error {
 var err error
 c.once.Do(func(){err=c.Conn.Close();if c.onClose!=nil {c.onClose(err)}})
 return err
}
// The filter could not reach the origin: refuse the app's handshake (a reset,
// as for any connection whose outbound failed) so it tries another address.
func (c *openboxFilterConn) HandshakeFailure(cause error) error {
 var err error
 c.once.Do(func(){err=N.ReportHandshakeFailure(c.Conn,cause);_=c.Conn.Close();if c.onClose!=nil {c.onClose(cause)}})
 return err
}
''')
print('Integrated content-filter source and mobile binding')
