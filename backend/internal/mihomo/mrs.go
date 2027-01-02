package mihomo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// MRSEncoder 把 Mihomo 的纯文本 provider 载荷转成 .mrs 二进制。
//
// 上游 v0.1.511 的 mihomo.yaml 里,domain / ipcidr 两类 provider 全部是 format: mrs,
// classical 仍是 format: text(见真机 .5 的 data/mihomo/rules:22 个 .mrs + 4 个 .txt)。
// .mrs 是 zstd + protobuf,自己实现不划算,直接调内核自带的转换命令;上游 530 的
// 中间文件就是纯文本(一行一条),不用再拼 YAML 引号:
//
//	mihomo convert-ruleset <behavior> text <in.txt> <out.mrs>
type MRSEncoder func(behavior, payload string) ([]byte, error)

// MihomoMRSEncoder 用指定的 mihomo 可执行文件实现 MRSEncoder。
// 临时文件放在系统临时目录,调用结束即删;失败按 60 秒超时处理。
func MihomoMRSEncoder(mihomoExe string) MRSEncoder {
	return func(behavior, payload string) ([]byte, error) {
		if mihomoExe == "" {
			return nil, errors.New("没有 mihomo 可执行文件,无法生成 .mrs")
		}
		dir, err := os.MkdirTemp("", "openbox-mrs-")
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		in := filepath.Join(dir, "in.txt")
		out := filepath.Join(dir, "out.mrs")
		if err := os.WriteFile(in, []byte(payload), 0o600); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, mihomoExe, "convert-ruleset", behavior, "text", in, out)
		cmd.WaitDelay = 2 * time.Second
		if b, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("mihomo convert-ruleset 失败: %v: %s", err, truncateText(string(b), 200))
		}
		return os.ReadFile(out)
	}
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
