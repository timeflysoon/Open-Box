package clientapp

import (
	"context"
	"errors"
	"fmt"

	"github.com/timeflysoon/Open-Box/backend/internal/shareservers"
)

// POST /api/openbox/client-app/share-codes/{x}/rotate:换这台服务器的配对码和代数,协议凭据一起换并立即应用。
// 对齐上游 v0.1.511:新配对码/随机代数写入配对状态;协议有可换密码时一并换(见 shareservers.Rekey),
// 内核在运行就部署一次(即使没有可换的密码 / 服务器停用,511 也部署并回 restarted)。

// ErrServerNotFound 表示档案里没有这台共享服务器(接口回 404)。
var ErrServerNotFound = errors.New("没有这台共享服务器")

// 部署结果的三种应用情况,取值与前端 OpenboxShareCodeRotated.applied 一致。
const (
	AppliedSaved     = "saved"
	AppliedRestarted = "restarted"
	AppliedFailed    = "failed"
)

// DeployResult 是一次部署的结果(deploystate.Service.Run 的返回值里本服务关心的三项)。
type DeployResult struct {
	OK      bool
	Busy    bool
	Message string
}

// ShareRotated 是 POST share-codes/{x}/rotate 的响应,字段与前端 OpenboxShareCodeRotated 一一对应。
type ShareRotated struct {
	PairCode string         `json:"pairCode"`
	Gen      string         `json:"gen"`
	Server   map[string]any `json:"server"`
	Applied  string         `json:"applied"`
	Message  string         `json:"message,omitempty"`
}

// RotateShare 处理 rotate。sid 不合格或档案里没有这台服务器返回 ErrServerNotFound;
// 档案里别的共享服务器有不合格的项(整份 servers 写回时被校验拦下)返回 *InputError。
func (s *Service) RotateShare(ctx context.Context, sid string) (ShareRotated, error) {
	if !validShareID(sid) {
		return ShareRotated{}, ErrServerNotFound
	}
	if s.UpdateServer == nil {
		return ShareRotated{}, ErrUnavailable
	}

	// 同一把锁串行化所有共享服务器 App 码的写:两次 rotate、rotate 与 share-codes 不会互相踩。
	s.shareMu.Lock()
	server, err := s.UpdateServer(ctx, sid, func(m map[string]any) error {
		_, err := shareservers.Rekey(m, s.Rand)
		return err
	})
	if err != nil {
		s.shareMu.Unlock()
		return ShareRotated{}, err
	}
	pair, err := newPairCode(s.Rand)
	if err != nil {
		s.shareMu.Unlock()
		return ShareRotated{}, err
	}
	gen, err := randomShareGen(s.Rand)
	if err != nil {
		s.shareMu.Unlock()
		return ShareRotated{}, err
	}
	hash := shareservers.ConnectionHash(server)
	now := s.now().UnixMilli()
	var st state
	err = s.Store.Update(stateFile, &st, func() error {
		if st.Shares == nil {
			st.Shares = map[string]*shareState{}
		}
		st.Shares[sid] = &shareState{PairCode: pair, Gen: gen, ConnectionHash: hash, At: now}
		return nil
	})
	s.shareMu.Unlock()
	if err != nil {
		return ShareRotated{}, fmt.Errorf("服务器密码已更换,但保存新配对码失败,请再换一次: %w", err)
	}

	out := ShareRotated{PairCode: pair, Gen: gen, Server: server, Applied: AppliedSaved}
	if s.Deploy == nil || s.Running == nil {
		return out, nil
	}
	running, err := s.Running(ctx)
	switch {
	case errors.Is(err, ErrUnavailable): // 面板不在路由器上,没有内核可重启
		return out, nil
	case err != nil:
		out.Applied, out.Message = AppliedFailed, "无法确认内核是否在运行,新密码已保存,请稍后在面板里手动部署: "+err.Error()
		return out, nil
	case !running:
		return out, nil // 内核没起:新密码在下次启动时生效
	}
	switch res := s.Deploy(ctx); {
	case res.OK:
		out.Applied = AppliedRestarted
	case res.Busy:
		out.Applied, out.Message = AppliedFailed, "已有一次部署在进行,新密码已保存,等它结束后请在面板里再部署一次"
	default:
		out.Applied, out.Message = AppliedFailed, res.Message
		if out.Message == "" {
			out.Message = "部署失败"
		}
	}
	return out, nil
}
