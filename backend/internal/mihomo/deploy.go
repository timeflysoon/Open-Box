package mihomo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// 把装配结果落盘,并做语法校验(双内核 3e-5 的收尾部分)。
//
// 上游 511 的落盘在部署/切换步骤里做:
//   - `<etc>/mihomo.yaml` 写整份配置(0600);
//   - `<etc>/mihomo-entry-bypass.nft` 写入口 nft(内容后面补一个换行),没有就删掉;
//   - `<etc>/mihomo.inputs` 写 64 位小写十六进制输入指纹(无换行;算法见 inputs.go Fingerprint);
//   - `<etc>/router-kernel` 写 `mihomo` 一个词;
//   - OpenWrt 的 dnsmasq 模式再写 `<etc>/mihomo-dnsmasq`(内容 `dnsmasq`),否则删掉。
//   warning / nodeDirectResolution / monitoring 等部署元数据属于 `<etc>/config.meta.json`,不写进 mihomo.inputs。
//
// 这些文件名与内容都按上游口径;真正的「切换 + 失败回滚 + 拉起服务」在第 5 步做,这里只负责把文件写对。

// ArtifactPaths 是落盘用到的路径(对应上游 Tr() 里的 mihomoConfig / mihomoEntryBypass / mihomoInputs / routerKernel / mihomoDnsmasq)。
type ArtifactPaths struct {
	Config       string
	Inputs       string
	EntryBypass  string
	RouterKernel string
	DNSMasq      string
}

// ArtifactMeta 是落盘伴生文件要用到的口径(目前只有 OpenWrt 的 dnsmasq 模式标记)。
type ArtifactMeta struct {
	DNSMasq bool // OpenWrt 且档案 dns.mode 是 dnsmasq
}

// WriteInputs 把输入指纹写进 mihomo.inputs(0600,64 位小写 hex,无换行)。
// 空指纹(测试里的最小假件)跳过写入,不覆盖已有文件。
func WriteInputs(fs FS, path, fingerprint string) error {
	if path == "" || fingerprint == "" {
		return nil
	}
	return fs.WriteFile(path, []byte(fingerprint), 0o600)
}

// fsSnapshot 是单个文件在 FS 上的快照(恢复用)。
type fsSnapshot struct {
	path    string
	data    []byte
	existed bool
}

func captureFS(fs FS, paths ...string) []fsSnapshot {
	out := make([]fsSnapshot, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if !fs.Exists(p) {
			out = append(out, fsSnapshot{path: p})
			continue
		}
		b, err := fs.ReadFile(p)
		if err != nil {
			out = append(out, fsSnapshot{path: p, existed: true, data: nil})
			continue
		}
		out = append(out, fsSnapshot{path: p, existed: true, data: b})
	}
	return out
}

func restoreFS(fs FS, snaps []fsSnapshot) error {
	var problems []string
	for i := len(snaps) - 1; i >= 0; i-- {
		s := snaps[i]
		if s.path == "" {
			continue
		}
		if !s.existed {
			if fs.Exists(s.path) {
				if err := fs.Remove(s.path); err != nil {
					problems = append(problems, err.Error())
				}
			}
			continue
		}
		if err := fs.WriteFile(s.path, s.data, 0o600); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// WriteArtifacts 把装配结果写成 mihomo.yaml 与几个伴生文件。空内容按上游的做法删除旧文件。
// 任一文件写失败时把已写的文件全部恢复回原样(全有或全无),不留半套伴生文件。
func WriteArtifacts(fs FS, paths ArtifactPaths, res *BuildResult, meta ArtifactMeta) error {
	if res == nil || res.Config == nil {
		return errors.New("mihomo: 没有装配结果可写")
	}
	text, err := MarshalYAML(res.Config)
	if err != nil {
		return err
	}
	writeInputs := paths.Inputs != "" && res.Fingerprint != ""
	allSnaps := captureFS(fs, paths.Config, paths.EntryBypass, paths.RouterKernel, paths.DNSMasq, paths.Inputs)
	snapByPath := map[string]fsSnapshot{}
	for _, s := range allSnaps {
		snapByPath[s.path] = s
	}
	var written []string
	abort := func(err error) error {
		var snaps []fsSnapshot
		for i := len(written) - 1; i >= 0; i-- {
			if s, ok := snapByPath[written[i]]; ok {
				snaps = append(snaps, s)
			}
		}
		if rerr := restoreFS(fs, snaps); rerr != nil {
			return fmt.Errorf("%w；恢复旧文件失败: %v", err, rerr)
		}
		return err
	}
	if err := fs.WriteFile(paths.Config, text, 0o600); err != nil {
		return abort(err)
	}
	written = append(written, paths.Config)
	if err := writeOrRemove(fs, paths.EntryBypass, res.Entry, "\n"); err != nil {
		return abort(err)
	}
	written = append(written, paths.EntryBypass)
	if err := writeOrRemove(fs, paths.RouterKernel, "mihomo", "\n"); err != nil {
		return abort(err)
	}
	written = append(written, paths.RouterKernel)
	if paths.DNSMasq != "" {
		if err := writeOrRemove(fs, paths.DNSMasq, map[bool]string{true: "dnsmasq", false: ""}[meta.DNSMasq], "\n"); err != nil {
			return abort(err)
		}
		written = append(written, paths.DNSMasq)
	}
	if writeInputs {
		if err := WriteInputs(fs, paths.Inputs, res.Fingerprint); err != nil {
			return abort(err)
		}
	}
	return nil
}

func writeOrRemove(fs FS, path, text, suffix string) error {
	if path == "" {
		return nil
	}
	if text == "" {
		if fs.Exists(path) {
			return fs.Remove(path)
		}
		return nil
	}
	return fs.WriteFile(path, []byte(text+suffix), 0o600)
}

// CheckArgs 是 `mihomo -t` 的参数(-d 是工作目录,-f 是要检查的配置文件)。
// 单独拆出来是为了在没装 Mihomo 的机器上也能核对参数形状。
func CheckArgs(configPath, homeDir string) []string {
	args := []string{"-t"}
	if homeDir != "" {
		args = append(args, "-d", homeDir)
	}
	return append(args, "-f", configPath)
}

// CheckError 是 `mihomo -t` 判定配置不合法(内容是它的输出,已截断)。
// 归因(validate.go)靠它区分「配置有毛病」和「环境有问题」(找不到 mihomo / 超时):后者不该把
// 剩下的节点一律算成坏节点。
type CheckError struct{ Output string }

func (e *CheckError) Error() string { return "mihomo 配置校验失败:" + e.Output }

// Check 跑 `mihomo -t`。通过返回 nil;配置不合法返回 *CheckError;超时 / 跑不起来返回普通 error。超时 20 秒。
// 原版 Mihomo 不认 openbox-* 补丁键时会报出来——装配出来的配置要过这一关,得用发布包里那份补丁内核。
func Check(ctx context.Context, exe, configPath, homeDir string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, CheckArgs(configPath, homeDir)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		text := trimOutput(out.String(), err)
		if ctx.Err() != nil {
			return fmt.Errorf("mihomo 配置校验超时(%s):%s", timeout, text)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return &CheckError{Output: text}
		}
		return fmt.Errorf("运行 mihomo 失败:%w", err)
	}
	return nil
}

func trimOutput(out string, err error) string {
	out = string(bytes.TrimSpace([]byte(out)))
	if out == "" {
		return err.Error()
	}
	if len(out) > 2000 {
		out = out[:2000] + "…"
	}
	return out
}

// joinWarnings 把调用方给的 warning 与装配时跳过项的警告并成一段文字(换行分隔),都没有则返回空串。
func joinWarnings(meta string, built []string) string {
	var parts []string
	if meta != "" {
		parts = append(parts, meta)
	}
	parts = append(parts, built...)
	return strings.Join(parts, "\n")
}
