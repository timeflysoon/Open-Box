// Package panelseed 是「全新安装时的面板设置」:把上游 v0.1.509 随包的那份面板设置
// 快照(storage-defaults.json)和那张默认背景图(background-image.txt,data URL)写进
// app_storage,新装用户第一次打开面板看到的就是上游那套主题、圆角、透明度和背景。
//
// 为什么需要它:面板设置(面板语言、圆角、主题、透明度、模糊、隐藏项、阈值…)存在
// app_storage 的 config/* 行里,前端只在「后端一条都没有」时才把自己代码里的出厂值
// 回传上去。上游在面板进程启动时就把随包快照整份写进库(panel/server/system/
// seed-defaults.mjs 的 seedDefaultStorage),所以上游新装机器上库里有 74 行 config/*
// 和一行 __background_image__;main 之前没有这一步,新装机器库是空的,前端于是回传
// 自己的出厂值(透明度 90 / 模糊 10、没有背景图),看起来和上游不一样:
// 上游新装就有默认背景图(设置页「面板背景」右侧显示 local-image-…),
// 透明度 75 / 模糊 7,圆角 16。
//
// 只在「库里还没有任何 config/* 行」时写(与上游同一个判据):已经在用的安装一律不动,
// 用户改过的值不会被默认值盖掉。
package panelseed

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

//go:embed defaults/storage-defaults.json
var storageDefaultsJSON []byte

//go:embed defaults/background-image.txt
var backgroundImageTXT []byte

// SettingPrefix 是面板设置行的 key 前缀(与上游一致,裸 key、不带 openbox/)。
const SettingPrefix = "config/"

// BackgroundKey 是背景图那一行的 key(上游原样,裸 data URL;main 读的时候会兼容两种写法)。
const BackgroundKey = "__background_image__"

// LoadError 表示随包文件坏了。内嵌文件是编译期常量,出现它就说明代码有问题。
type LoadError struct{ msg string }

func (e *LoadError) Error() string { return "panelseed: " + e.msg }

var (
	once    sync.Once
	entries map[string]string
	bg      string
	loadErr error
)

func load() (map[string]string, string, error) {
	once.Do(func() {
		var raw map[string]any
		if err := json.Unmarshal(storageDefaultsJSON, &raw); err != nil {
			loadErr = &LoadError{"defaults/storage-defaults.json 不是合法 JSON: " + err.Error()}
			return
		}
		// 与上游 loadStorageDefaults 同一套过滤:只认 config/ 开头、值必须是字符串,
		// 访问密码这类 config/access-* 绝不预置(否则等于给所有新机器设了同一个密码)。
		out := make(map[string]string, len(raw))
		for k, v := range raw {
			s, ok := v.(string)
			if !ok || !strings.HasPrefix(k, SettingPrefix) || strings.HasPrefix(k, "config/access-") {
				continue
			}
			out[k] = s
		}
		entries = out
		img := strings.TrimSpace(string(backgroundImageTXT))
		if strings.HasPrefix(img, "data:image/") {
			bg = img
		}
	})
	return entries, bg, loadErr
}

// DefaultEntries 返回随包的面板设置(键 → 原样字符串值)。调用方可以改返回值,不影响下次调用。
func DefaultEntries() (map[string]string, error) {
	e, _, err := load()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(e))
	for k, v := range e {
		out[k] = v
	}
	return out, nil
}

// DefaultBackground 返回随包的默认背景图(data URL)。没有或格式不对时返回空串。
func DefaultBackground() string {
	_, b, _ := load()
	return b
}

// Seed 在「库里还没有任何 config/* 行」时写入随包的默认面板设置与默认背景图,
// 返回写入的行数(含背景图那一行)。已经有设置时什么都不做,返回 0。
func Seed(st *store.Store) (int, error) {
	if st == nil {
		return 0, nil
	}
	e, img, err := load()
	if err != nil {
		return 0, err
	}
	existing, err := st.RawList(SettingPrefix)
	if err != nil {
		return 0, fmt.Errorf("panelseed: 读已有面板设置失败: %w", err)
	}
	if len(existing) > 0 {
		return 0, nil
	}
	n := 0
	for k, v := range e {
		if err := st.PutSettingRaw(k, v); err != nil {
			return n, fmt.Errorf("panelseed: 写 %s 失败: %w", k, err)
		}
		n++
	}
	if img != "" {
		// 上游写的也是裸 data URL(不是 JSON),读的路径两种都认(见 store.normalizeBackground)。
		if err := st.PutSettingRaw(BackgroundKey, img); err != nil {
			return n, fmt.Errorf("panelseed: 写默认背景图失败: %w", err)
		}
		n++
	}
	return n, nil
}

// RepairKey 是「补一次默认背景」的标记(与上游 openbox/repair/* 同一套命名)。
// 20261228 这一轮补上默认背景开关:旧安装如果仍是无图+空地址,只补这一次。
const RepairKey = "openbox/repair/panel-defaults-20261228"

// 前端 store/settings.ts 的出厂值:只在用户没动过(还是这两个数)时才改。
const (
	frontendTransparent = "90"
	frontendBlur        = "10"
)

// Repair 给「在补充播种逻辑之前装上的机器」补一次默认背景,只做一次(标记键)。
//
// 为什么需要:上游新装机器的默认背景是随包播种的,main 以前没有这一步,已经装好的机器
// 库里既没有 __background_image__、也没有自定义背景地址 —— 面板上「面板背景」那行是空的,
// 整块页面也没有上游那张模糊背景。这里是 main 自己补自己的历史欠账:
//   - 已经有背景(库里存了图,或用户填了地址)→ 什么都不做,只打标记
//   - 没有图也没有地址 → 写入随包那张图 + 上游默认的 local-image-… 地址;
//     透明度 / 模糊**只在还是前端出厂值 90 / 10 时**才改成 75 / 7,用户调过的值不动
//
// 只跑一次:标记写进库以后不再进这段。用户之后把背景清掉也不会被重新塞回来。
func Repair(st *store.Store) (bool, error) {
	if st == nil {
		return false, nil
	}
	if _, done, err := st.SettingRaw(RepairKey); err != nil || done {
		return false, err
	}
	e, img, err := load()
	if err != nil {
		return false, err
	}
	mark := func() error {
		return st.PutSettingRaw(RepairKey, time.Now().UTC().Format(time.RFC3339))
	}
	// 已经有图或有地址:不是这次要修的形态
	if _, hasImage, err := st.SettingRaw(BackgroundKey); err != nil {
		return false, fmt.Errorf("panelseed: 读取背景图失败: %w", err)
	} else if hasImage {
		return false, mark()
	}
	if url, ok, err := st.SettingRaw("config/custom-background-image"); err != nil {
		return false, fmt.Errorf("panelseed: 读取背景地址失败: %w", err)
	} else if ok && strings.TrimSpace(url) != "" {
		return false, mark()
	}
	if img == "" {
		return false, nil
	}
	if err := st.PutSettingRaw(BackgroundKey, img); err != nil {
		return false, fmt.Errorf("panelseed: 补默认背景图失败: %w", err)
	}
	if name := strings.TrimSpace(e["config/custom-background-image"]); name != "" {
		if err := st.PutSettingRaw("config/custom-background-image", name); err != nil {
			return false, fmt.Errorf("panelseed: 写默认背景地址失败: %w", err)
		}
	}
	if v := strings.TrimSpace(e["config/custom-background-enabled"]); v != "" {
		if err := st.PutSettingRaw("config/custom-background-enabled", v); err != nil {
			return false, fmt.Errorf("panelseed: 写默认背景开关失败: %w", err)
		}
	}
	if v, ok, err := st.SettingRaw("config/dashboard-transparent"); err != nil {
		return false, fmt.Errorf("panelseed: 读取透明度设置失败: %w", err)
	} else if ok && v == frontendTransparent {
		if want, ok := e["config/dashboard-transparent"]; ok {
			if err := st.PutSettingRaw("config/dashboard-transparent", want); err != nil {
				return false, err
			}
		}
	}
	if v, ok, err := st.SettingRaw("config/blur-intensity"); err != nil {
		return false, fmt.Errorf("panelseed: 读取模糊设置失败: %w", err)
	} else if ok && v == frontendBlur {
		if want, ok := e["config/blur-intensity"]; ok {
			if err := st.PutSettingRaw("config/blur-intensity", want); err != nil {
				return false, err
			}
		}
	}
	return true, mark()
}
