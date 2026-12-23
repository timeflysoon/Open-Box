package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// EntryTableName 是内核入口旁路在 nft 里的表(与 openwrt/initd/openbox 的 NFT_TABLE 一致)。
const EntryTableName = "openbox"

// ApplyEntryBypassWithText 与 ApplyEntryBypass 相同,但允许调用方直接给出旧入口正文用于失败回滚
// (调用方从磁盘读出的旧内容,不依赖 FileSnapshot 内部字段)。
func ApplyEntryBypassWithText(ctx context.Context, exec Runner, dir, entryFile, entryText, oldText string, dnsmasqMode bool) error {
	if exec == nil {
		// 非 OpenWrt / 测试环境没有 nft:只负责文件落盘。
		return writeEntryBypassFile(entryFile, entryText)
	}
	if err := applyEntryTable(ctx, exec, dir, entryText, dnsmasqMode); err != nil {
		return err
	}
	if err := writeEntryBypassFile(entryFile, entryText); err != nil {
		_ = applyEntryTable(ctx, exec, dir, oldText, dnsmasqMode)
		return err
	}
	return nil
}

func writeEntryBypassFile(path, text string) error {
	if path == "" {
		return nil
	}
	text = strings.TrimSpace(text)
	if text == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return store.WriteFileAtomic(path, []byte(strings.TrimRight(text, "\n")+"\n"), 0o644)
}

func runNftEntry(ctx context.Context, exec Runner, args ...string) (RunResult, error) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return exec(cctx, "nft", args...)
}

func nftEntryErr(prefix string, res RunResult, err error) error {
	msg := strings.TrimSpace(res.Stderr)
	if msg == "" {
		msg = strings.TrimSpace(res.Stdout)
	}
	if msg == "" && err != nil {
		msg = err.Error()
	}
	if res.Code != 0 {
		return fmt.Errorf("%s（nft 退出码 %d）：%s", prefix, res.Code, msg)
	}
	return fmt.Errorf("%s：%s", prefix, msg)
}

func applyEntryTable(ctx context.Context, exec Runner, dir, entryText string, dnsmasqMode bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("建目录失败:%w", err)
	}
	entry := strings.TrimSpace(entryText)
	listRes, _ := runNftEntry(ctx, exec, "list", "table", "inet", EntryTableName)
	exists := listRes.Code == 0
	var b strings.Builder
	if exists {
		b.WriteString("delete table inet " + EntryTableName + "\n")
	}
	dnsOut := ""
	if dnsmasqMode {
		if uidRes, uerr := exec(ctx, "id", "-u", "dnsmasq"); uerr == nil && uidRes.Code == 0 {
			uid := strings.TrimSpace(uidRes.Stdout)
			if _, herr := strconv.Atoi(uid); herr == nil {
				dnsOut = "\tchain dns_out {\n" +
					"\t\ttype filter hook output priority -150; policy accept;\n" +
					"\t\tmeta skuid " + uid + " meta l4proto { tcp, udp } th dport 53 meta mark set meta mark or 0x02000000 ct mark set ct mark or 0x02000000\n" +
					"\t}\n"
			}
		}
	}
	guards := ""
	for _, name := range []string{"terminal_dns_egress", "terminal_dns_forward"} {
		if strings.Contains(entry, "chain "+name) {
			continue
		}
		r, rerr := runNftEntry(ctx, exec, "-s", "list", "chain", "inet", EntryTableName, name)
		if rerr != nil || r.Code != 0 {
			continue
		}
		lines := strings.Split(strings.TrimRight(r.Stdout, "\n"), "\n")
		if len(lines) > 2 {
			guards += strings.Join(lines[1:len(lines)-1], "\n") + "\n"
		}
	}
	if entry == "" && dnsOut == "" && guards == "" {
		if !exists {
			return nil
		}
		res, rerr := runNftEntry(ctx, exec, "delete", "table", "inet", EntryTableName)
		if rerr != nil || res.Code != 0 {
			if rerr != nil || !strings.Contains(strings.ToLower(res.Stderr+res.Stdout), "no such file") {
				return nftEntryErr("无法在线更新入口旁路规则", res, rerr)
			}
		}
		return nil
	}
	b.WriteString("table inet " + EntryTableName + " {\n")
	if dnsOut != "" {
		b.WriteString(dnsOut)
	}
	if entry != "" {
		b.WriteString(entry)
		if !strings.HasSuffix(entry, "\n") {
			b.WriteString("\n")
		}
	}
	if guards != "" {
		b.WriteString(guards)
	}
	b.WriteString("}\n")
	path := filepath.Join(dir, "entry-switch.nft")
	if err := store.WriteFileAtomic(path, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("写 %s 失败:%w", path, err)
	}
	defer os.Remove(path)
	if res, rerr := runNftEntry(ctx, exec, "-f", path); rerr != nil || res.Code != 0 {
		return nftEntryErr("无法在线更新入口旁路规则", res, rerr)
	}
	return nil
}

// EntryBypassText 读入口文件正文(不存在返回空串,用于失败回滚)。
func EntryBypassText(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
