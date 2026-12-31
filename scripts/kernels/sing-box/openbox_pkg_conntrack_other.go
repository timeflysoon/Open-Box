//go:build !linux

package openbox

// 只有 Linux 有 netfilter 连接跟踪
func FlushTunFlows() (uint, error) { return 0, nil }

func (*TunFlowBatch) Forget() (uint, error) { return 0, nil }
