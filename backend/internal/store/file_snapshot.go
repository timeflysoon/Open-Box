package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// FileSnapshot 是一个文件在某一刻的完整内容快照。用于部署/热更新/切换失败或取消时
// 把入口规则、部署元数据、配置等文件原子地恢复回原样。
type FileSnapshot struct {
	Path    string
	data    []byte
	existed bool
	mode    os.FileMode
}

// CaptureFile 读取 path 此刻的内容;文件不存在也记为合法快照(Restore 时会删除)。
func CaptureFile(path string) FileSnapshot {
	s := FileSnapshot{Path: path}
	if path == "" {
		return s
	}
	b, err := os.ReadFile(path)
	if err == nil {
		s.data = b
		s.existed = true
		s.mode = 0o600
		if fi, serr := os.Stat(path); serr == nil {
			s.mode = fi.Mode().Perm()
		}
	}
	return s
}

// Existed 报告快照时文件是否存在。
func (s FileSnapshot) Existed() bool { return s.existed }

// Restore 把文件恢复成快照时的样子:原来存在就原子写回,原来不存在就删掉。
func (s FileSnapshot) Restore() error {
	if s.Path == "" {
		return nil
	}
	if !s.existed {
		if err := os.Remove(s.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("删除 %s 失败: %w", s.Path, err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return fmt.Errorf("建目录 %s 失败: %w", filepath.Dir(s.Path), err)
	}
	mode := s.mode
	if mode == 0 {
		mode = 0o600
	}
	if err := WriteFileAtomic(s.Path, s.data, mode); err != nil {
		return fmt.Errorf("恢复 %s 失败: %w", s.Path, err)
	}
	return nil
}

// CaptureFiles 按给定顺序抓取多份文件快照。
func CaptureFiles(paths ...string) []FileSnapshot {
	out := make([]FileSnapshot, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, CaptureFile(p))
	}
	return out
}

// RestoreFiles 逆序恢复文件快照,并把各步错误汇总返回。
func RestoreFiles(snaps []FileSnapshot) error {
	var problems []string
	for i := len(snaps) - 1; i >= 0; i-- {
		if err := snaps[i].Restore(); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if len(problems) > 0 {
		return errors.New(joinProblems(problems))
	}
	return nil
}

func joinProblems(problems []string) string {
	out := ""
	for i, p := range problems {
		if i > 0 {
			out += "; "
		}
		out += p
	}
	return out
}
