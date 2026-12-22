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

// WriteArtifacts 把装配结果写成 mihomo.yaml 与几个伴生文件。空内容按上游的做法删除旧文件。
func WriteArtifacts(fs FS, paths ArtifactPaths, res *BuildResult, meta ArtifactMeta) error {
	if res == nil || res.Config == nil {
		return errors.New("mihomo: 没有装配结果可写")
	}
	text, err := MarshalYAML(res.Config)
	if err != nil {
		return err
	}
	if err := fs.WriteFile(paths.Config, text, 0o600); err != nil {
		return err
	}
	if err := writeOrRemove(fs, paths.EntryBypass, res.Entry, "\n"); err != nil {
		return err
	}
	if err := writeOrRemove(fs, paths.RouterKernel, "mihomo", "\n"); err != nil {
		return err
	}
	if paths.DNSMasq != "" {
		if err := writeOrRemove(fs, paths.DNSMasq, map[bool]string{true: "dnsmasq", false: ""}[meta.DNSMasq], "\n"); err != nil {
			return err
		}
	}
	return WriteInputs(fs, paths.Inputs, res.Fingerprint)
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
