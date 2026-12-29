package traffic

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/timeflysoon/Open-Box/backend/internal/singbox"
	"github.com/timeflysoon/Open-Box/backend/internal/taskmetrics"
)

const (
	// DefaultInterval 是采样间隔。
	DefaultInterval = 10 * time.Second
	flushEvery      = 60 * time.Second
	unknown         = "未知"
)

// Collector 定时读内核的连接快照,算出增量记进 Store。
//
// 规则:
//   - 第一次读到(或内核断开、再连上之后的第一次)只当基线,不记数:这之前的累计量不是这段时间发生的;
//   - 总量取累计总量的增量(比上次小说明内核重启过,按从 0 开始算);
//   - 连接按 id 记增量,第一次见到的连接记全部已传量并算一条连接,消失的连接丢掉;
//   - 在两次采样之间开了又关的短连接,进不了各节点的数,只在总量里,就是前端说的「没采样到的短连接」。
type Collector struct {
	Source func(ctx context.Context) (singbox.KernelSnapshot, error)
	Store  *Store
	Now    func() time.Time
	// KeepMonths 返回档案里的保留月数(取不到返回 0,按 12 个月)。
	KeepMonths func() int
	// OnError 收到采样 / 写盘的错误(内核没在跑是常态,调用方自己决定怎么记)。
	OnError func(error)

	have             bool
	lastUp, lastDown int64
	seen             map[string][2]int64

	maintMu          sync.Mutex
	maintainedDay    string
	maintainedMonths int
	pruned           bool
	collapseQueue    []string
	collapseAttempts map[string]int
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func leaf(chains []string) string {
	if len(chains) == 0 || chains[0] == "" {
		return unknown
	}
	return chains[0]
}

// Tick 采样一次。
func (c *Collector) Tick(ctx context.Context) error {
	snap, err := c.Source(ctx)
	if err != nil {
		c.have = false // 断开期间的变化不可信,重新连上后重新建基线
		return err
	}
	seen := make(map[string][2]int64, len(snap.Conns))
	if !c.have {
		for _, k := range snap.Conns {
			seen[k.ID] = [2]int64{k.Upload, k.Download}
		}
		c.have, c.lastUp, c.lastDown, c.seen = true, snap.UploadTotal, snap.DownloadTotal, seen
		return nil
	}
	d := Delta{Up: snap.UploadTotal - c.lastUp, Down: snap.DownloadTotal - c.lastDown, DirectTags: snap.DirectTags}
	if d.Up < 0 {
		d.Up = snap.UploadTotal
	}
	if d.Down < 0 {
		d.Down = snap.DownloadTotal
	}
	direct := map[string]bool{}
	for _, t := range snap.DirectTags {
		direct[t] = true
	}
	for _, k := range snap.Conns {
		seen[k.ID] = [2]int64{k.Upload, k.Download}
		// 516:没有出站链(或链首为空)的连接不参与节点/终端/目标统计；上游
		// TrafficCollector 在解析叶子前就跳过这类边界连接，避免「未知」行随周期波动。
		if len(k.Chains) == 0 || k.Chains[0] == "" {
			continue
		}
		prev, old := c.seen[k.ID]
		it := Item{Client: k.Source, Node: leaf(k.Chains), Host: k.Host, Up: k.Upload - prev[0], Down: k.Download - prev[1]}
		if !old {
			it.Up, it.Down, it.Conns = k.Upload, k.Download, 1
		} else if it.Up < 0 || it.Down < 0 {
			it.Up, it.Down = k.Upload, k.Download
		}
		if it.Up == 0 && it.Down == 0 && it.Conns == 0 {
			continue
		}
		if it.Client == "" {
			it.Client = unknown
		}
		if it.Host == "" {
			it.Host = k.DestIP
		}
		if it.Host == "" {
			it.Host = unknown
		}
		it.Direct = direct[it.Node]
		d.Conns += it.Conns
		d.Items = append(d.Items, it)
	}
	c.lastUp, c.lastDown, c.seen = snap.UploadTotal, snap.DownloadTotal, seen
	if d.Up == 0 && d.Down == 0 && d.Conns == 0 && len(d.Items) == 0 {
		return nil
	}
	now := c.now()
	if err := c.Store.Record(now, d); err != nil {
		return err
	}
	return nil
}

// pruneIfDue 对齐 526 pruneIfDue：每天(或保留月数改变后)做一次有界剪枝，
// 并扫描 >300 个访问目标的小时/整日桶放入队列；首次最多追赶 60 天。
func (c *Collector) pruneIfDue(now time.Time) {
	months := 0
	if c.KeepMonths != nil {
		months = c.KeepMonths()
	}
	normalized := normalizeKeepMonths(months)
	day := now.Format(dayLayout)
	c.maintMu.Lock()
	if c.maintainedDay == day && c.maintainedMonths == normalized {
		c.maintMu.Unlock()
		return
	}
	catchup := !c.pruned
	c.maintMu.Unlock()

	batchDays := PruneBatchDays
	if catchup {
		batchDays = PruneCatchupBatchDays
	}
	if err := c.Store.PruneBatch(now, normalized, batchDays); err != nil {
		if c.OnError != nil {
			c.OnError(err)
		}
		return
	}
	buckets, scanErr := c.Store.UncollapsedBuckets(now)
	c.maintMu.Lock()
	c.pruned = true
	c.maintainedDay = day
	c.maintainedMonths = normalized
	if scanErr == nil {
		seen := make(map[string]bool, len(c.collapseQueue)+len(buckets))
		for _, b := range c.collapseQueue {
			seen[b] = true
		}
		for _, b := range buckets {
			if !seen[b] {
				c.collapseQueue = append(c.collapseQueue, b)
				seen[b] = true
			}
		}
	}
	c.maintMu.Unlock()
	if scanErr != nil && c.OnError != nil {
		c.OnError(scanErr)
	}
}

// collapseOne 对齐 526 collapseOne：一次 flush 最多处理 6 个候选桶。
// 折叠成功的小时桶（键含 '@'）继续消费下一个，整日桶成功后结束本轮；
// 失败时桶移到队尾，累计第 4 次失败丢弃并交给 OnError 记录日志，避免坏桶卡死队列。
func (c *Collector) collapseOne() {
	for i := 0; i < 6; i++ {
		c.maintMu.Lock()
		if len(c.collapseQueue) == 0 {
			c.maintMu.Unlock()
			return
		}
		day := c.collapseQueue[0]
		c.collapseQueue = c.collapseQueue[1:]
		c.maintMu.Unlock()

		hourly := strings.IndexByte(day, '@') >= 0
		if _, err := c.Store.CollapseBucket(day); err != nil {
			c.maintMu.Lock()
			if c.collapseAttempts == nil {
				c.collapseAttempts = map[string]int{}
			}
			c.collapseAttempts[day]++
			attempt := c.collapseAttempts[day]
			if attempt > 3 {
				delete(c.collapseAttempts, day)
			} else {
				c.collapseQueue = append(c.collapseQueue, day)
			}
			c.maintMu.Unlock()
			if c.OnError != nil {
				c.OnError(fmt.Errorf("[traffic] 折叠历史域名桶失败(%s, attempt=%d):%v", day, attempt, err))
			}
			if !hourly {
				return
			}
			continue
		}
		c.maintMu.Lock()
		if c.collapseAttempts != nil {
			delete(c.collapseAttempts, day)
		}
		c.maintMu.Unlock()
		if !hourly {
			return
		}
	}
}

// Run 按 interval 采样,直到 ctx 结束;60s 的 flush 定时器与 526 flushLoop 同节拍：
// 每次先 Flush，再 pruneIfDue，再消费历史桶队列；退出前再写一次盘。
func (c *Collector) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	flushTick := time.NewTicker(flushEvery)
	defer flushTick.Stop()
	c.pruneIfDue(c.now())
	report := func(err error) {
		if err != nil && c.OnError != nil {
			c.OnError(err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			report(c.Store.Flush())
			return
		case <-tick.C:
			start := time.Now()
			err := c.Tick(ctx)
			report(err)
			taskmetrics.Observe("traffic.poll", time.Since(start), err)
		case <-flushTick.C:
			start := time.Now()
			err := c.Store.Flush()
			report(err)
			now := c.now()
			c.pruneIfDue(now)
			c.collapseOne()
			taskmetrics.Observe("traffic.flush", time.Since(start), err)
		}
	}
}
