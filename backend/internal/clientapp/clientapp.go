// Package clientapp 是「客户端 App」页面(手机 / 电脑 App 与路由器配合)在路由器这一侧的服务层。
//
// 包内实现按上游 v0.1.511 的真实行为对齐:路由器信息与地区分流校验/默认、共享网络 share-codes/pair/rotate 封包协议、
// 导出文件与 token 配置的 bundle 外形与指纹、公开 regions/background、内容过滤同步与文档快照。
// 对应接口、字段与协议细节见 docs/DESIGN.md 第 8 节与 docs/UPSTREAM-DIFF.md。
package clientapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/contentfilter"
	"github.com/timeflysoon/Open-Box/backend/internal/geodata"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// DefaultRouterName 是取不到主机名时用的名字(前端 serverInfoDefaults.name 注释写的是「Open-Box」)。
const DefaultRouterName = "Open-Box"

// hostname 取这台机器的主机名(上游 routerName / 导出文件 router.name 用的就是它)。
// 取不到才回 DefaultRouterName:上游那边 os.hostname() 抛错会整个接口 500,这里退一步,不值得为它打不开页面。
func hostname() string {
	if h, err := os.Hostname(); err == nil {
		if h = strings.TrimSpace(h); h != "" {
			return h
		}
	}
	return DefaultRouterName
}

// stateFile 是本包的数据文件(<状态目录>/client-app.json)。后面的条目(配对码、同步开关等)也存在这里,
// 所以读改写一律走 store.Update,不覆盖别的字段。
const stateFile = "client-app"

type state struct {
	RouterID string `json:"routerId,omitempty"`
	// Config 是本地分流(客户端配置)的同步状态,见 clientconfig.go。
	Config *configState `json:"clientConfig,omitempty"`
	// Egress 是上一次按出口 IP 判出的国家,见 egress.go。
	Egress *EgressCountry `json:"egressCountry,omitempty"`
	// Shares 是共享网络服务器的 App 码状态(服务器 id → 配对码、代数、封好的节点分享链接),见 sharecodes.go。
	Shares map[string]*shareState `json:"shareCodes,omitempty"`
	// Devices 是 App 在线配对后的设备(token 哈希 + 密钥),见 devices.go。
	Devices []*device `json:"clientDevices,omitempty"`
	// ShareDevices 是共享网络服务器配对过的客户端设备。
	ShareDevices []*shareDevice `json:"shareClientDevices,omitempty"`
}

// ClientBuilt 是「客户端那一份内核配置」及其附带信息,字段与 internal/clientbuild.Built 一一对应。
// 这里单独定义是为了不引 clientbuild(它引 singbox,而 profile 的测试又引本包,会成环)。
type ClientBuilt struct {
	Config    map[string]any
	Flags     []any
	RuleSets  []string
	RuleFiles map[string]any
	DirectTag string
	Failover  any
	Source    map[string]any
	View      map[string]any
	Kernel    string
}

// ServerInfo 是档案里的路由器标识(serverInfo),四个字段都可以空;511 的空值也输出四个键。
type ServerInfo struct {
	Name    string `json:"name"`
	Icon    string `json:"icon"`
	IconSVG string `json:"iconSvg"`
	Region  string `json:"region"`
}

// EgressCountry 是按出口 IP 判出的国家;没判过时 Info 里是 null。
type EgressCountry struct {
	At      int64  `json:"at"`
	Country string `json:"country"`
	IP      string `json:"ip"`
}

// Info 是 GET /api/openbox/client-app/info 的响应,字段与前端 OpenboxClientAppInfo 一一对应。
type Info struct {
	RouterID               string         `json:"routerId"`
	RouterName             string         `json:"routerName"`
	LanAddresses           []string       `json:"lanAddresses"`
	LanSubnets             []string       `json:"lanSubnets"`
	PanelPort              int            `json:"panelPort"`
	ShareRegions           []Group        `json:"shareRegions"`
	ShareRegionsCustomized bool           `json:"shareRegionsCustomized"`
	DefaultShareRegions    []Group        `json:"defaultShareRegions"`
	ServerInfo             ServerInfo     `json:"serverInfo"`
	ServerInfoDefaults     serverDefault  `json:"serverInfoDefaults"`
	EgressCountry          *EgressCountry `json:"egressCountry"`
}

type serverDefault struct {
	Name string `json:"name"`
}

// Service 组装 Info。字段都是依赖,测试里换假的。
type Service struct {
	pairLimit      *pairLimiter
	sharePairLimit *pairLimiter
	Store          *store.Store
	// Profile 读完整档案(*profile.Service.Get 的包装)。
	Profile func(ctx context.Context) (map[string]any, error)
	// LAN 返回局域网地址和 IPv4 网段(system.LAN)。为空时两项都回空数组。
	LAN func() (addrs, subnets []string)
	// PanelPort 是面板(本后端)监听的端口,拼进 App 码;0 表示不知道。
	PanelPort int
	// Rand 生成路由器 ID 的随机源,默认 crypto/rand。
	Rand io.Reader
	// DetectEgress 查一次出口公网 IP 和它所在国家(两位大写代码);nil = 不支持,POST egress-country 回 503。
	DetectEgress func(ctx context.Context) (ip, country string, err error)
	// Running 报告内核服务在不在运行;nil = 不知道,POST egress-country 回 503。
	Running func(ctx context.Context) (bool, error)
	// Now 取当前时间,默认 time.Now(测试里换假的)。
	Now func() time.Time
	// KDFIter 是配对码封包的 PBKDF2 迭代次数,0 = DefaultSealIter(60 万次);只有测试会改小。
	KDFIter int
	// ContentFilter 取启用的内容过滤集合的快照(*contentfilter.Service.Snapshot 的包装),并进导出文件与 App 按 token 取配置共用的明文。
	// nil = 明文里不带 contentFilter 这一项;返回 *contentfilter.TooLargeError 时导出和同步如实报 *ContentFilterTooLargeError。
	ContentFilter func(ctx context.Context) (contentfilter.Snapshot, error)
	// ContentFilterBuilt 取合并文档(含 Body),给 token 子资源 .../content-filter/:hash;nil 时从 ContentFilter 重编码文档字段。
	ContentFilterBuilt func(ctx context.Context) (*contentfilter.Built, error)

	// Geo 是随包规则库(526 布局:geodata.tar.gz + manifest.json,按需解到 <data>/geo-cache);
	// RulesetDir 是用户规则集链接编出的本地规则集目录(list-<hash>.srs)。
	// App 经 config/:token/rule-set/:tag 取规则集文件时按这两处找;空 = 对应的一类回 404。
	Geo        *geodata.Store
	RulesetDir string
	// BuildClient 生成客户端那一份内核配置(config / flags / ruleFiles / directTag / failover / source / view),
	// 由 internal/clientbuild 实现。nil = 导出与 App 按 token 取配置回 503(纯前端联调、单元测试)。
	BuildClient func(ctx context.Context) (*ClientBuilt, error)
	// Version 是面板 / 后端的版本号,写进 bundle 的 router.openboxVersion。
	Version string

	// UpdateServer 在档案里原子地改一台共享服务器:读出 id 对应的那一台(副本)交给 change 修改再写回,没有这台回 ErrServerNotFound
	// (profile.Service.UpdateServer 的包装,把它的错误换成本包的)。nil = 不支持,share-codes/{x}/rotate 回 503。
	UpdateServer func(ctx context.Context, id string, change func(server map[string]any) error) (map[string]any, error)
	// Deploy 做一次部署(deploystate.Service.Run 的包装);换了共享服务器的密码后用它让新密码生效。nil = 只存不部署。
	Deploy func(ctx context.Context) DeployResult

	keys      keyCache    // 当前这一代配对码派生出的密钥,只在内存里
	syncLimit syncLimiter // 公开取回接口(共享服务器 App 码)按来源 IP 的失败限速
	sealOnce  sync.Once
	sealSem   chan struct{} // 同一时刻最多几份封包在生成,见 acquireSeal

	shareMu sync.Mutex // 串行化共享服务器 App 码的所有写(POST share-codes 等),也让 20 万次派生一次只跑一份
}

// PortOf 取 "host:port" 里的端口;格式不对或不在 1~65535 返回 0。
func PortOf(listen string) int {
	_, p, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

// RouterID 返回这台路由器的 ID:32 位小写十六进制随机数,第一次用到时生成并保存,之后不变。
// 它会出现在 App 码里,换了 ID 就等于换了一台路由器,所以不提供更换。
func (s *Service) RouterID(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var st state
	err := s.Store.Update(stateFile, &st, func() error {
		if validRouterID(st.RouterID) {
			return errNoChange
		}
		id, err := newRouterID(s.Rand)
		if err != nil {
			return err
		}
		st.RouterID = id
		return nil
	})
	if err != nil && !errors.Is(err, errNoChange) {
		return "", fmt.Errorf("读取路由器 ID 失败: %w", err)
	}
	return st.RouterID, nil
}

// errNoChange 让 store.Update 在不需要改动时跳过写盘。
var errNoChange = errors.New("clientapp: no change")

func validRouterID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func newRouterID(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, 16)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("生成随机数失败: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// Info 汇总路由器标识、局域网、地区分流和路由器名称。读不到档案时报错,不猜默认值。
func (s *Service) Info(ctx context.Context) (Info, error) {
	id, err := s.RouterID(ctx)
	if err != nil {
		return Info{}, err
	}
	prof, err := s.Profile(ctx)
	if err != nil {
		return Info{}, fmt.Errorf("读取档案失败: %w", err)
	}
	si := serverInfoOf(prof["serverInfo"])
	regions, customized := regionsOf(prof["shareRegions"])
	addrs, subnets := []string{}, []string{}
	if s.LAN != nil {
		a, n := s.LAN()
		if a != nil {
			addrs = a
		}
		if n != nil {
			subnets = n
		}
	}
	// 路由器名用主机名,不用档案里的 serverInfo.name:上游 v0.1.462 的 issued() 是 routerName: os.hostname(),
	// v0.1.509 的 handleClientConfigGet 里同样调 os.hostname。serverInfo.name 只走下面 serverInfo 那一项。
	return Info{
		RouterID: id, RouterName: hostname(),
		LanAddresses: addrs, LanSubnets: subnets, PanelPort: s.PanelPort,
		ShareRegions: regions, ShareRegionsCustomized: customized, DefaultShareRegions: DefaultShareRegions(),
		ServerInfo: si, ServerInfoDefaults: serverDefault{Name: DefaultRouterName},
		EgressCountry: s.cachedEgress(),
	}, nil
}

// serverInfoOf 取档案里的 serverInfo;不是对象时当作没设置。只认四个字符串字段,别的忽略。
func serverInfoOf(v any) ServerInfo {
	m, ok := v.(map[string]any)
	if !ok {
		return ServerInfo{}
	}
	str := func(k string) string { s, _ := m[k].(string); return s }
	return ServerInfo{Name: str("name"), Icon: str("icon"), IconSVG: str("iconSvg"), Region: str("region")}
}

// regionsOf 取档案里的地区分流。没存、存了空数组 = 默认三组(customized=false)。
// 存了东西但读不出来(保存时会校验,但手工改坏的文件仍可能出现)= 给默认三组并标成「改过」,
// 这样前端的「恢复默认」仍然能点,不会因为一份坏数据让整页打不开。
func regionsOf(v any) (groups []Group, customized bool) {
	arr, ok := v.([]any)
	if v == nil || (ok && len(arr) == 0) {
		return DefaultShareRegions(), false
	}
	if !ok {
		return DefaultShareRegions(), true
	}
	raw, err := json.Marshal(arr)
	if err != nil {
		return DefaultShareRegions(), true
	}
	if err := json.Unmarshal(raw, &groups); err != nil {
		return DefaultShareRegions(), true
	}
	for i := range groups {
		groups[i].fill()
	}
	return groups, true
}

// fill 把 nil 切片换成空切片,编成 JSON 时是 [] 而不是 null(前端直接对它们取长度和遍历)。
func (g *Group) fill() {
	if g.Regions == nil {
		g.Regions = []string{}
	}
	if g.Rules == nil {
		g.Rules = []Rule{}
	}
	if g.DNS.DirectExtras == nil {
		g.DNS.DirectExtras = []DNSUpstream{}
	}
	if g.DNS.ProxyExtras == nil {
		g.DNS.ProxyExtras = []DNSUpstream{}
	}
}
