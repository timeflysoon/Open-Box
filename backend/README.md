# backend/ — 自研后端(取代上游的 panel/server)

面板前端(`panel/`)通过 HTTP 调用的所有 `/api/...` 接口,由这里实现。目标是**自己写、自己维护**,不打包上游闭源后端为依赖;行为与默认尽量对齐上游同版本(见 HANDOFF 第五、六节)。
目录名故意不用 `panel/server`:同步脚本会把 `panel/server` 从 main 里剔除,而 `backend/` 在 `sync-main.sh` 的 `KEEP` 里,不会被上游覆盖。

## 接手前先读(按顺序)
1. `docs/ALIGNMENT.md`:对齐口径与有意例外 A~E、G、H(唯一正本,其他文档只链接它)。
2. 本文件,再读 `HANDOFF.md`:规则、协作约定、同步与 KEEP 规则、红线。
3. `STATUS.md`:当前状态、待办、已知限制、推送前后的 CI 门禁(**每批推送前后必做**)。历史在 `git log -- backend`,不在文档里。
4. 按需:`docs/ENDPOINTS.md`(前端调用的全部接口,是接口契约,改接口时读)、`docs/DESIGN.md`(设计决定与双内核切换)、`docs/UPSTREAM-DIFF.md`(对上游真机比对的结论,写代码前先看相关一节)。

## 怎么接着做(不用再问维护者)
1. **先对账,再动手**:`git fetch` 后把 `git log --oneline origin/main -- backend/` 和 `STATUS.md` 的待办对照着看;每次推送前再 `git fetch` 一次,避免和别人重复。
2. 取 `STATUS.md` 待办里的第一项,**同时写测试**(没有测试的不算完成)。
3. 完成后更新 `STATUS.md`(待办 / 状态 / 已知限制有变化就改),**与代码放在同一个提交里**;提交说明格式 `backend: <做了什么>`。一次提交只做一件事。
4. 遇到要决策的事:**不要停,不要问**。先看 `docs/DESIGN.md` 的「已按默认处理的事项」,有默认就按默认做并在提交说明里写明;没有默认就按「对齐最新上游」(例外 A~E、G、H 除外)定结论,反推不出就换方法继续反推,直到对齐为止。只有触碰红线(`core/HANDOFF.md` 第五、六节)、或满足 `STATUS.md`「CI 门禁」的停止条件才停。
5. 前端的接口调用和 `docs/ENDPOINTS.md` 对不上(漏了、多了、类型变了):先改 `docs/ENDPOINTS.md`,再改实现,同一个提交里完成。
6. 改 `core/` 的批次:`.github/workflows/backend.yml` 只在 `backend/**` 或它自己变动时才跑,**不覆盖 `core/`**。只改 core 的推送不会有任何检查,这是正常的;推送前必须在 `core/` 下本地跑 `go vet ./...` 和 `go test ./...`(见 `core/HANDOFF.md` 第二节)。同一批如果也改了 `backend/`,仍要按 STATUS「CI 门禁」等 Backend 全绿。

## 工作约定
- **对齐**:口径与例外 A~E、G、H 见 `docs/ALIGNMENT.md`,这里不重复。
- **工作流文件**:`.github/workflows/backend.yml` 和 `release-backend.yml` 不许删、不许改(维护者要求改的除外);同步脚本多次把它们悄悄删掉,发现不在就恢复,步骤见 STATUS 文首「CI 门禁」第 1 条。
- **产品边界**:有意例外 A~E、G、H 见 `docs/ALIGNMENT.md`;后端没有「激活 / 授权」概念,`/api/openbox/activation*` 只返回固定的「无需激活」状态。
- **变更安全**:见 `docs/DESIGN.md`「变更安全」一节。
- **目录**:自研只放 `backend/`;`panel/server/` 与上游同步目录(`openwrt/`、`debian/`、`docker/`、`docs/` 等)会被同步覆盖,不要往里放自研改动。上游安装包不必进 `backend/`。

## 维护者的工作方式(接手的 AI 请遵守)
- 维护者在 Windows 上用 Git Bash。**默认方式(AI 跑在维护者本机)**:remote 用 `git@github-timeflysoon:timeflysoon/Open-Box.git`(`~/.ssh/config` 里 timeflysoon 账号的 Host 别名;不要用 `git@github.com`,会 Permission denied),在 main 上直接提交并推送,**不出 .patch、不 force push**。每批推送前先 `git fetch`,基于最新 `origin/main` 在干净检出上验证。推送前后的检查见 STATUS 文首「CI 门禁」。
- **只有拿不到推送权限的沙箱**才出 `.patch`:基于最新 `origin/main` 做 `git format-patch -1`,另一份干净克隆上 `git apply --check` 通过再交;维护者把补丁下载到 `E:\Projects`,在 Git Bash 里 `git am` 并推送。此时需要读他本机的文件,给一段 **PowerShell 脚本把内容写进剪贴板**,他直接粘贴回来;不要让他在磁盘上生成文件(保护固态硬盘),要他贴回来的输出尽量短。
- 云端验证走 GitHub Actions(没有路由器的环境验证不了「需真机」的条目)。
- 前端联调:在 `panel/` 下 `ZASHBOARD_DEV_PROXY_TARGET=http://<路由器IP>:<端口> npm run dev`,把前端的 `/api` 代理到真实后端。
- 沟通用中文,简洁,先说结论。

## 已知限制

- **站点集翻面(FlipSyncer)只覆盖 sing-box**。`internal/singbox/flipsync.go` 每 3 秒读内核各 selector 组当前的选择,变了就重写
  `data/flip/obflip-<id>.json` 开关文件(sing-box 监视本地 rule-set 文件自动重载)。**mihomo 下不做这件事**:
  - mihomo 的部署路径不使用这套开关文件——它的 DNS 方向由 `internal/mihomo/dnsconfig.go` 的 `BuildDNSConfig`
    按 `classOf` 直接编译进 `mihomo.yaml` 的 `nameserver-policy` / `fake-ip-filter` / `rule-providers`,
    改这些要重写整份配置并让内核重载,不是「改一个被监视的文件」;
  - mihomo 只认 file 型 provider(`internal/mihomo/provider.go`),不认 sing-box 的 `.srs` 二进制 rule-set,
    `internal/mihomo/flipsets_test.go` 三层护栏(产物 / 整份配置 / 源码字面量)明确锁住「不要把 obflip 集合接到 mihomo 上」;
  - mihomo 侧也没有对应的轮询同步器(`grep -rl Ticker internal/mihomo` 无命中)。

  所以 `FlipSyncer.Active` 仍然只认 sing-box(内核是 mihomo 时什么也不做)。要支持 mihomo 需要先设计一套
  「重写 mihomo.yaml 的 DNS 段 + 触发内核重载」的机制,不能用 sing-box 的开关文件硬套。

- **`detectedNodeDns` 是「读出来的」,不是联网探测的。** 上游 v0.1.500 的登录 / 预览响应带一个
  `detectedNodeDns`,面板拿到后自动填进「订阅 DNS 解析」,保存时再带 `nodeDnsAuto: true` 告诉服务端
  这份值是自动填的。它的来源不是探测:上游二进制里对应 `engine.extractClashNodeDNS` /
  `engine.extractSingboxNodeDNS` / `engine.normalizeDetectedNodeDNS`,就是从订阅原文的 `dns` 段里
  读地址。本仓库同样实现:
  - `internal/sub/dns.go` 切出顶层 `dns` 段读候选:Clash 的 `proxy-server-nameserver` →
    `default-nameserver` → `nameserver`(三组都收,顺序即优先级);sing-box 取 `dns.servers`
    的 `address` 或 1.12 起的 `type` + `server` 写法,带 `detour` 的排前面。
  - `internal/subs/nodedns.go` 的 `DetectNodeDNS` 挑第一个可用的,过滤本机 / 内网 / 链路本地 /
    组播 / `localhost` / 单段名字;DoH、DoT 的 host 是域名时必须配上同一份配置里的明文 IP 当
    `bootstrap`(没有就整条不填 —— `validateNodeDNS` 存不下没 bootstrap 的域名地址)。
  - 记录里的 `nodeDnsAuto` 由保存请求决定:`true` = 前端填的是预览值,下次还能覆盖;不传 = 手填,
    以后不再覆盖。面板侧在 `AddSubscriptionDialog.vue` 的 `maybeFillDetectedNodeDns`。

  与上游的一处差异:上游的 `nodeDns` 只有 `url`,本仓库的还多一个可选 `bootstrap`,
  所以自动填的值有时会带 `bootstrap`(见上一条要求)。链接类订阅(v2ray / base64 / 粘贴的
  纯节点行)没有 `dns` 段,这些来源不预填。

## 目录(以实际为准)
```
backend/
  README.md  HANDOFF.md  STATUS.md  .gitignore  go.mod
  cmd/openbox-backend/        入口与接线(main.go)
  internal/api/<分组>/        HTTP 处理函数,与 docs/ENDPOINTS.md 的分组一一对应
  internal/<业务包>/          服务层:订阅(sub、subs)、节点组、规则集、配置与部署(singbox)、DNS(dnsfilter、dnsforward、dnssync ...)、
                              观测(traffic、latencyhistory、sitelatency、nodeinfo、nodequality ...)、客户端 App(clientapp、subshare ...)、
                              鉴权(auth)、存储(store,原子写)、core 子进程客户端(core)等
  internal/system/            会改系统的代码(DNS 接管、服务控制、路径、虚拟终端等),通过接口抽象,测试用假实现
  packaging/  打包与发布:build-*.sh、service/(procd 与 systemd 脚本)、versions.env(install / uninstall / update 三个脚本在仓库根 scripts/)
  docs/       ALIGNMENT.md  DESIGN.md  ENDPOINTS.md  UPSTREAM-DIFF.md
```
包的完整列表看 `ls internal`;新增包时不用改这里,STATUS 的条目里写明包名即可。
