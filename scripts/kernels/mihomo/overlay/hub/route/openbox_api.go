package route

import (
	"encoding/json"
	"github.com/metacubex/chi"
	"github.com/metacubex/chi/render"
	"github.com/metacubex/http"
	OB "github.com/metacubex/mihomo/component/openbox"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/listener"
	"github.com/metacubex/mihomo/tunnel"
	"net"
	"net/netip"
	"strconv"
	"time"
)

func openboxRouter() http.Handler {
	r := chi.NewRouter()
	r.Get("/probes", func(w http.ResponseWriter, r *http.Request) { render.JSON(w, r, OB.Queue()) })
	r.Get("/listeners", func(w http.ResponseWriter, r *http.Request) {
		render.JSON(w, r, render.M{"listeners": listener.OpenBoxActiveListeners()})
	})
	r.Get("/tun", func(w http.ResponseWriter, r *http.Request) {
		ready, failure := listener.OpenBoxTunStatus()
		render.JSON(w, r, render.M{"ready": ready, "error": failure})
	})
	r.Get("/recent-routes", func(w http.ResponseWriter, r *http.Request) {
		render.JSON(w, r, render.M{"routes": tunnel.OpenBoxRecentRoutes()})
	})
	r.Post("/probes/snapshot", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Conditions     []OB.ProbeCondition `json:"conditions"`
			KeepAlive      bool                `json:"keepAlive"`
			ProbeTimeoutMs int64               `json:"probeTimeoutMs"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&q) != nil || len(q.Conditions) > 4096 {
			http.Error(w, "invalid conditions", 400)
			return
		}
		if q.ProbeTimeoutMs >= 1000 && q.ProbeTimeoutMs <= 60000 {
			OB.SetDefaultProbeTimeout(time.Duration(q.ProbeTimeoutMs) * time.Millisecond)
		}
		render.JSON(w, r, OB.Snapshot(q.Conditions))
	})
	r.Put("/bandwidth", openboxBandwidthUpdate())
	r.Put("/policy-selection", func(w http.ResponseWriter, r *http.Request) {
		var update struct {
			Group, Name           string
			Config                json.RawMessage
			ChangeEntry, ChangeTun bool
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
		if decoder.Decode(&update) != nil || update.Group == "" || update.Name == "" || len(update.Config) == 0 {
			http.Error(w, "invalid policy selection", http.StatusBadRequest)
			return
		}
		if err := executor.ApplyOpenBoxPolicy(r.Context(), update.Group, update.Name, update.Config, update.ChangeEntry, update.ChangeTun); err != nil {
			render.Status(r, http.StatusBadRequest)
			render.JSON(w, r, newError(err.Error()))
			return
		}
		render.NoContent(w, r)
	})
	r.Post("/bandwidth/probe", openboxBandwidthProbe())
	r.Put("/wan-exits", openboxWanExitsUpdate())
	r.Post("/wan-probe", openboxWanProbe())
	r.Post("/failover/connections", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Group, Previous, Selected, URL, Expected, Reason string
			MaxAgeMS                                         int64
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil ||
			q.Group == "" || q.Previous == "" || q.Selected == "" || q.URL == "" ||
			q.MaxAgeMS <= 0 || q.MaxAgeMS > int64((24*time.Hour)/time.Millisecond) {
			http.Error(w, "invalid failover connection scope", 400)
			return
		}
		closed, pending := tunnel.CloseOpenBoxFailoverConnections(q.Group, q.Previous, q.Selected, q.URL, q.Expected, time.Duration(q.MaxAgeMS)*time.Millisecond, q.Reason)
		render.JSON(w, r, render.M{"closed": closed, "pending": pending})
	})
	return r
}
func openboxProbeMetadata(address string) (*C.Metadata, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	meta := &C.Metadata{NetWork: C.TCP, Type: C.INNER, DstPort: uint16(p)}
	if addr, err := netip.ParseAddr(host); err == nil {
		meta.DstIP = addr.Unmap()
	} else {
		meta.Host = host
	}
	return meta, nil
}
