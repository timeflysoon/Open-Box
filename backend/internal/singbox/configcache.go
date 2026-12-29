package singbox

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// configSummary 是内核控制接口需要从正式配置里读的那点东西:控制地址、secret、direct 出站名。
// 系统资源每秒都会读一次连接快照、终端测试一次要读多次配置;在 J4125 上反复把几十 KB JSON
// 解成 map 很费 CPU。按文件内容哈希缓存,配置一变(内容变了)就重新解析,行为与每次现读一致。
type configSummary struct {
	file   string
	hash   [32]byte
	addr   string
	secret string
	direct []string
	ok     bool
}

var configSummaryCache struct {
	sync.Mutex
	entry configSummary
}

func loadConfigSummary(configFile string) (addr, secret string, direct []string, err error) {
	b, err := readLimited(configFile, 16<<20)
	if err != nil {
		return "", "", nil, fmt.Errorf("读不到当前配置: %w", err)
	}
	sum := sha256.Sum256(b)
	configSummaryCache.Lock()
	e := configSummaryCache.entry
	if e.ok && e.file == configFile && e.hash == sum {
		d := append([]string(nil), e.direct...)
		configSummaryCache.Unlock()
		return e.addr, e.secret, d, nil
	}
	configSummaryCache.Unlock()

	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		return "", "", nil, errors.New("当前配置不是合法 JSON")
	}
	addr, secret = controllerOf(cfg)
	if addr == "" {
		return "", "", nil, errors.New("配置里没有开启控制接口")
	}
	direct = directTagsOf(cfg)
	configSummaryCache.Lock()
	configSummaryCache.entry = configSummary{file: configFile, hash: sum, addr: addr, secret: secret, direct: direct, ok: true}
	configSummaryCache.Unlock()
	return addr, secret, append([]string(nil), direct...), nil
}
