package singbox

// 部署「确认在跑」之后的三件事,都对齐上游 v0.1.462 system/deploy.mjs 第 8~9 步:
//   - 看两眼的间隔(verifySettle);
//   - auto_redirect 起不来时把降级后的配置写盘,按纯 tun 再起一次(applyRebuilt);
//   - 确认在跑之后继续在后台盯一阵(lateWatch),晚崩的照样降级或回滚。

import (
	"context"
	"errors"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/deploycancel"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelrestart"
	"github.com/timeflysoon/Open-Box/backend/internal/kernelwatch"
	"github.com/timeflysoon/Open-Box/backend/internal/store"
)

// verifySettle 是第二眼之前的等待(上游 VERIFY_SETTLE_MS = 3000)。
func (d *Deployer) verifySettle() time.Duration {
	if d.VerifySettle > 0 {
		return d.VerifySettle
	}
	return kernelwatch.VerifySettle
}

// applyRebuilt 把降级重生成的配置写盘:规则集旁路按新配置重算、入口旁路一起换,
// 然后原子替换配置(保留 .prev 不动 —— 那份仍是这次部署之前的配置)。
func (d *Deployer) applyRebuilt(ctx context.Context, built *Built) error {
	if built == nil {
		return errors.New("降级后重新生成的配置是空的")
	}
	bypass, err := d.Files.ResolveBypass(ctx, built.BypassPlan, built.FakeIPPools)
	if err != nil {
		return err
	}
	built.Bypass = bypass
	if _, werr := d.Files.WriteLocalSetsFlip(ctx, built.Config, built.DirectHosts, built.FlipFlags); werr != nil {
		return werr
	}
	data, err := built.JSON()
	if err != nil {
		return err
	}
	// 配置与入口文件成对替换:入口写失败(或删旧入口失败)时把配置也放回去,
	// 否则磁盘上是「新配置 + 旧入口」或「新配置 + 无入口」的半截状态。
	snaps := store.CaptureFiles(d.configPath(), d.EntryFile)
	if err := store.WriteFileAtomic(d.configPath(), data, 0o600); err != nil {
		_ = store.RestoreFiles(snaps)
		return err
	}
	if d.EntryFile != "" {
		if err := writeEntryFile(d.EntryFile, built.Entry); err != nil {
			_ = store.RestoreFiles(snaps)
			return err
		}
	}
	return nil
}

// errWatchStale 表示这次盯防已经过时,不该再动系统。
var errWatchStale = errors.New("这次部署已经被新的部署取代,后台盯防不再动作")

// inDeployLock 在部署锁里做一件会动系统的事,并在锁里再确认一次自己没过时。
//
// 后台盯防与部署/回滚共用同一把锁(上游 api/deploy-runner.mjs 是把晚崩盯防排在同一个部署任务里
// 串行跑的):盯防正在降级重启时用户再点部署,会拿到「已有一次部署正在进行」,而不是两边同时
// 重启内核;反过来,盯防等完一段发现又有新部署开始了(代次变了),就收手不碰系统。
func (d *Deployer) inDeployLock(gen int64, fn func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gen.Load() != gen {
		return errWatchStale
	}
	return fn()
}

// lateWatch 构造「确认在跑之后继续盯」的那段(上游 deploy.mjs 的 lateCrashWatch)。
// 返回 nil 表示一直正常;非 nil 是那次晚崩的处理结果(已回滚或已降级成功)。
func (d *Deployer) lateWatch(mark logMark, autoRedirect, fallbackTried bool) func(context.Context) *DeployResult {
	gen := d.gen.Load()
	return func(ctx context.Context) *DeployResult {
		w := &kernelwatch.Watcher{
			Comm:          kernelwatch.Comm{Name: "sing-box"},
			AutoRedirect:  autoRedirect,
			FallbackTried: fallbackTried,
			Mark0:         mark,
			VerifySettle:  d.verifySettle(),
			Status: func(ctx context.Context) (bool, error) {
				st, err := d.Service.Status(ctx, d.ServiceName)
				if err != nil {
					return false, err
				}
				return st.Running, nil
			},
			Mark: func(ctx context.Context) kernelwatch.Mark { return d.kernelLogMark(ctx) },
			Fatal: func(ctx context.Context, m kernelwatch.Mark, newPidsOnly bool) string {
				return lastFatal(d.kernelLogLines(ctx), m, newPidsOnly)
			},
			Rebuild: func(ctx context.Context) error {
				return d.inDeployLock(gen, func() error {
					nb, err := d.Rebuild(ctx, map[string]any{"tun": map[string]any{"autoRedirect": false}})
					if err != nil {
						return err
					}
					return d.applyRebuilt(ctx, nb)
				})
			},
			Restart: func(ctx context.Context) error {
				return d.inDeployLock(gen, func() error {
					res, err := d.Service.Do(ctx, d.ServiceName, "restart")
					if err != nil {
						return err
					}
					if !res.OK {
						return errors.New(describe(res, nil))
					}
					// 降级重启也是「面板刚重启过内核」:看门狗的宽限从这一刻起算。
					kernelrestart.Mark()
					return nil
				})
			},
			Rollback: func(ctx context.Context) string {
				// 回滚(停内核 → 还原 DNS → 撤防火墙)也走同一把锁;过时了就不动系统,
				// 这时结论会被「最近一次部署状态」那边丢掉(它按代次判断,与这里同一件事)。
				out := "已恢复直连"
				_ = d.inDeployLock(gen, func() error {
					out = d.rollbackSummary(ctx)
					return nil
				})
				return out
			},
			Sleep: sleep,
			// 新一代部署开始了,或者用户按了停止 / 回滚:都别再用这次部署的结论去动系统
			// (上游 deploy.mjs 的 `if (isStale() || isCancelled())`)。
			IsStale: func() bool { return d.gen.Load() != gen || deploycancel.Cancelled(ctx) },
		}
		out := w.Run(ctx)
		if out == nil {
			return nil
		}
		return &DeployResult{OK: out.OK, Stage: out.Stage, Message: out.Message, BadTags: []string{}}
	}
}
