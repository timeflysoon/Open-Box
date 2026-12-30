package clientapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
)

// App 公开路由(对齐上游 v0.1.402/v0.1.412):只校验 routerId,不要求设备 token。
// GET /client/v1/home/:routerId
// GET /client/v1/:routerId/regions
// GET /client/v1/:routerId/background
// GET /client/v1/:routerId/geodata/:tag

// requireRouter 校验路径里的 routerId 是否本机。不对一律 ErrTokenNotFound(404 not found,与上游一致)。
func (s *Service) requireRouter(ctx context.Context, routerID string) error {
	id, err := s.RouterID(ctx)
	if err != nil {
		return err
	}
	if routerID != id {
		return ErrTokenNotFound
	}
	return nil
}

// Home:GET /client/v1/home/:routerId → {ok:true}
func (s *Service) Home(ctx context.Context, routerID string) error {
	return s.requireRouter(ctx, routerID)
}

// PublicBackground 取面板背景图(不要求 token,只要 routerId 对)。
func (s *Service) PublicBackground(ctx context.Context, routerID string) (*BackgroundImage, error) {
	if err := s.requireRouter(ctx, routerID); err != nil {
		return nil, err
	}
	var f struct {
		Image string `json:"image"`
	}
	if _, err := s.Store.Load(backgroundFile, &f); err != nil {
		return nil, ErrTokenNotFound
	}
	typ, data, ok := parseImageDataURL(f.Image)
	if !ok {
		return nil, ErrTokenNotFound
	}
	sum := sha256.Sum256(data)
	return &BackgroundImage{Type: typ, Bytes: data, Version: hex.EncodeToString(sum[:8])}, nil
}

// PublicGeoPath 返回 geodata / 用户规则集 .srs 路径(不要求 token)。
func (s *Service) PublicGeoPath(ctx context.Context, routerID, tag string) (string, error) {
	if err := s.requireRouter(ctx, routerID); err != nil {
		return "", err
	}
	tag = strings.TrimSuffix(tag, ".srs")
	var path string
	switch {
	case geodata.ValidTag(tag):
		if s.Geo == nil || s.Geo.Manifest() == nil {
			return "", ErrTokenNotFound
		}
		p, err := s.Geo.Path(tag)
		if err != nil {
			return "", ErrTokenNotFound
		}
		path = p
	case listTagRe.MatchString(tag):
		if s.RulesetDir == "" {
			return "", ErrTokenNotFound
		}
		path = filepath.Join(s.RulesetDir, tag+".srs")
	default:
		return "", ErrTokenNotFound
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return "", ErrTokenNotFound
	}
	return path, nil
}

// RegionsPayload 是 GET .../regions 的响应(字段对齐上游公开面)。
type RegionsPayload struct {
	Version      string       `json:"version"`
	GlobalRadius int          `json:"globalRadius"`
	Groups       []Group      `json:"groups"`
	Nodes        []regionNode `json:"nodes"`
	Server       regionServer `json:"server"`
	Background   *regionBG    `json:"background"`
	TestSites    []TestSite   `json:"testSites"`
	TestSettings TestSettings `json:"testSettings"`
}

type regionNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	G    string `json:"g,omitempty"`
}

type regionServer struct {
	Name       string `json:"name"`
	Icon       string `json:"icon"`
	IconSVG    string `json:"iconSvg"`
	Region     string `json:"region"`
	RegionSVG  string `json:"regionSvg"`
	RegionAuto bool   `json:"regionAuto"`
}

type regionBG struct {
	Version     string `json:"version"`
	Transparent int    `json:"transparent"`
	Blur        int    `json:"blur"`
}

// Regions:GET /client/v1/:routerId/regions
// 规则展开(rules=2)依赖内核/规则库,本实现先回档案里的 groups 原文形状;version 对 groups JSON 摘要。
func (s *Service) Regions(ctx context.Context, routerID string) (RegionsPayload, error) {
	if err := s.requireRouter(ctx, routerID); err != nil {
		return RegionsPayload{}, err
	}
	info, err := s.Info(ctx)
	if err != nil {
		return RegionsPayload{}, err
	}
	groups := withHomeLanRules(info.ShareRegions, info.LanSubnets)
	raw := canonicalJSON(groups)
	sum := sha256.Sum256(raw)
	ver := hex.EncodeToString(sum[:8])

	nodes := []regionNode{}
	if s.Profile != nil {
		prof, err := s.Profile(ctx)
		if err == nil {
			if arr, ok := prof["servers"].([]any); ok {
				var st state
				_, _ = s.Store.Load(stateFile, &st)
				for _, it := range arr {
					m, _ := it.(map[string]any)
					if m == nil {
						continue
					}
					id, _ := m["id"].(string)
					name, _ := m["name"].(string)
					if id == "" {
						continue
					}
					n := regionNode{ID: id, Name: name}
					if st.Shares != nil && st.Shares[id] != nil {
						n.G = st.Shares[id].Gen
					}
					nodes = append(nodes, n)
				}
			}
		}
	}
	var bg *regionBG
	if img, err := s.PublicBackground(ctx, routerID); err == nil {
		bg = &regionBG{Version: img.Version, Transparent: settingInt(s, "config/dashboard-transparent"), Blur: settingInt(s, "config/blur-intensity")}
	}
	return RegionsPayload{
		Version: ver, GlobalRadius: s.GlobalRadius(), Groups: groups, Nodes: nodes,
		Server:     serverView(info),
		Background: bg, TestSites: s.TestSites(ctx), TestSettings: s.TestSettings(ctx),
	}, nil
}

// canonicalJSON 把任意值转成键按字典序的 JSON(511 的 /regions 整份响应与 version 摘要口径)。
func canonicalJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var generic any
	if err := json.Unmarshal(b, &generic); err != nil {
		return b
	}
	out, err := json.Marshal(generic)
	if err != nil {
		return b
	}
	return out
}

// serverView 是发给 App 的路由器标识(462 engine/server-info.mjs 的 serverInfoView):
// 名称空用 Open-Box,地区没手选用出口国家,图标 / 国旗按随包索引取。
func serverView(info Info) regionServer {
	det := ""
	if info.EgressCountry != nil {
		det = strings.ToUpper(info.EgressCountry.Country)
	}
	name := strings.TrimSpace(info.ServerInfo.Name)
	if name == "" {
		name = DefaultRouterName
	}
	region := strings.TrimSpace(info.ServerInfo.Region)
	regionAuto := region == ""
	if regionAuto {
		region = det
	}
	sv := regionServer{Name: name, Icon: info.ServerInfo.Icon, Region: region, RegionAuto: regionAuto}
	if sv.Icon != "" {
		sv.IconSVG = iconSVG(sv.Icon)
		if sv.IconSVG == "" {
			sv.IconSVG = info.ServerInfo.IconSVG
		}
	}
	sv.RegionSVG = iconSVG(region)
	return sv
}

// withHomeLanRules 把家里的 IPv4 网段放到每组规则最前面(action=proxy,回路由器)。
// 与 462 的 share-regions.mjs 一致:组里已经手写过同一网段就不重复加。
func withHomeLanRules(groups []Group, subnets []string) []Group {
	seen := map[string]bool{}
	lan := []string{}
	for _, n := range subnets {
		n = strings.TrimSpace(n)
		if n == "" || strings.Contains(n, ":") || seen[n] {
			continue
		}
		seen[n] = true
		lan = append(lan, n)
	}
	if len(lan) == 0 {
		return groups
	}
	out := make([]Group, len(groups))
	for i, g := range groups {
		written := map[string]bool{}
		for _, r := range g.Rules {
			if r.Type == "ipcidr" {
				written[strings.TrimSpace(r.Value)] = true
			}
		}
		auto := []Rule{}
		for _, n := range lan {
			if !written[n] {
				auto = append(auto, Rule{Type: "ipcidr", Value: n, Action: "proxy"})
			}
		}
		if len(auto) > 0 {
			rules := make([]Rule, 0, len(auto)+len(g.Rules))
			rules = append(rules, auto...)
			rules = append(rules, g.Rules...)
			g.Rules = rules
		}
		out[i] = g
	}
	return out
}

func settingInt(s *Service, key string) int {
	if s == nil || s.Store == nil {
		return 0
	}
	v, ok, err := s.Store.SettingRaw(key)
	if err != nil || !ok {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(v))
	return n
}
