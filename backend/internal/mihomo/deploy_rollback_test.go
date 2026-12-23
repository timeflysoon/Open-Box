package mihomo

import (
	"errors"
	"os"
	"testing"
)

type failingFS struct {
	*memFS
	failOn string
}

func (f *failingFS) WriteFile(p string, d []byte, mode os.FileMode) error {
	if p == f.failOn {
		return errors.New("flash full")
	}
	return f.memFS.WriteFile(p, d, mode)
}

func TestWriteArtifactsRollsBackOnFailure(t *testing.T) {
	fs := &failingFS{memFS: newMemFS()}
	const fp = "21e1140cac30b7318d572652319079601b666effa443be78490447babac17c24"
	paths := ArtifactPaths{
		Config: "/d/etc/mihomo.yaml", Inputs: "/d/etc/mihomo.inputs",
		EntryBypass: "/d/etc/mihomo-entry-bypass.nft", RouterKernel: "/d/etc/router-kernel",
		DNSMasq: "/d/etc/mihomo-dnsmasq",
	}
	old := map[string]string{
		paths.Config:       "old-config",
		paths.EntryBypass:  "old-entry",
		paths.RouterKernel: "old-kernel",
		paths.DNSMasq:      "old-dnsmasq",
		paths.Inputs:       "old-inputs",
	}
	for p, v := range old {
		fs.files[p] = []byte(v)
	}
	res := &BuildResult{Config: NewOrdered().Set("mode", "rule"), Entry: "new-entry", Fingerprint: fp}
	for _, failOn := range []string{paths.EntryBypass, paths.RouterKernel, paths.DNSMasq, paths.Inputs} {
		// 每次重置成旧内容
		for p, v := range old {
			fs.files[p] = []byte(v)
		}
		fs.failOn = failOn
		if err := WriteArtifacts(fs, paths, res, ArtifactMeta{DNSMasq: true}); err == nil {
			t.Fatalf("在 %s 写失败时应返回错误", failOn)
		}
		for p, want := range old {
			if got := string(fs.files[p]); got != want {
				t.Fatalf("在 %s 写失败后 %s 未恢复: got %q want %q", failOn, p, got, want)
			}
		}
	}
}
