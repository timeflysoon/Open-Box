# v0.1.526 Docker x64/arm64 离线镜像包预检表

日期：2026-12-28
范围：任务书「二、待做必做项 → 6. P2 随包内核、Geo 与打包资源」最后一项：
- OpenWrt `.ipk/.apk` 离线包、LuCI 上传安装、**Docker x64/arm64 离线镜像包**随发版项处理（本表只做 Docker 离线镜像包）。

约束：除 A~H 外与上游 526 对齐；A~H 不得复原；保留 main 既有自研后端、打包器、仓库地址与 520 已验证的 Docker `open-box-tun` 排除口径。

## 1. 静态预检（462 / main / 526）

| 项目 | 462 行为 | main 现状（预检时） | 526 基线（上游源码 / `.5` / Release） | 结论与动作 |
|---|---|---|---|---|
| Release 资产 | 上游 v0.1.462 Release 无 Docker 离线镜像资产（当时由 `scripts/build-docker.sh` 本机构建加载，默认 tag 硬编码 `open-box:0.1.346`） | `release-backend.yml` 只构建发布 `openbox-*-linux-{amd64,arm64}.tar.gz`、`.ipk/.apk`、`.sh`；无 Docker job、无 `open-box-*-docker-linux-*.tar.gz` 资产 | v0.1.526 Release 含 `open-box-v0.1.526-docker-linux-x64.tar.gz`（70,074,095 B）与 `-arm64.tar.gz`（66,027,436 B）及各自 `.sha256` | 补 Docker 双架构离线镜像构建、校验、上传并在 Publish release 发布 |
| 离线包命名/侧车 | `docker/install.sh` 匹配 `open-box-$VERSION-docker-linux-$ARCH.tar.gz`（x64/arm64）与 `.sha256` | `docker/install.sh` 已对齐 526（仅 `REPO=timeflysoon/Open-Box`），但发布工作流没有该资产，在线安装取不到 | 上游 Release 与 `docker/install.sh` 契约：`open-box-<v版本>-docker-linux-<x64/arm64>.tar.gz` + `.sha256`；镜像 tag `open-box:<版本无v>` | 打包脚本按此契约输出；为兼容 `scripts/build-docker.sh` 输入，工作流把 `openbox-<版本>-linux-<amd64/arm64>.tar.gz` 映成 `open-box-linux-<x64/arm64>.tar.gz`+`.sha256` |
| `scripts/build-docker.sh` | 校验旧 `panel/server` 原生包；无 tag 推导/约束、无 `EXPECTED_COMMIT` | 校验 Go 包 `meta.json` 架构/`panelRuntime=go-static`/ELF 架构；默认 tag 仍硬编码 `0.1.465`，不校验发布版本与源码提交 | 526 脚本要求 `meta.version` 为 `vX.Y.Z`、`meta.sourceCommit` 40 位十六进制（可传 `EXPECTED_COMMIT` 校验）；默认 tag `open-box:<version 去v>` 并拒绝不匹配 tag；校验失败不构建 | `scripts/build-docker.sh` 对齐 526；`build-package.sh` 的 `meta.json` 补 `sourceCommit`（`GITHUB_SHA` 优先，否则 `git rev-parse HEAD`） |
| 离线 tar.gz 导出 | 无；脚本只 `docker buildx build --load` | 无；无 `docker save`、无 `.sha256` | 上游 Release 的离线包可用 `docker load -i` 加载，加载 tag 为 `open-box:0.1.526`；`install.sh --offline --archive` 要求同名 `.sha256` 并校验 `docker load` | 新增 `scripts/build-docker-archive.sh`：校验版本/提交→调用 `build-docker.sh`→检查加载架构→`docker save | gzip -n`→写 `.sha256` |
| Docker 运行时 `docker/bin/panel-env` | 462 无此文件（无面板容器运行时） | 与 526 有差异：当前内存档位为 48/70、88/85、176/100、256/100 MiB | 上游 526 档位：<384MiB `48MiB/65`、<768MiB `72MiB/75`、<1152MiB `104MiB/75`、<1536MiB `176MiB/100`、其余 `224MiB/100` | 同步 526 的 `panel-env`，并用假 `/proc`/cgroup 边界 + 容器实际 env 验证；其余 `docker/` 文件除仓库名/README 说明外与 526 一致 |
| `docker/install.sh` | 支持 `--offline --archive`、`--offline --image`，校验同名 `.sha256`/镜像架构 | 与 526 仅 `REPO` 行不同（main 保持自研仓库）；520 清理逻辑、版本解析等均在 | 526 仅 `REPO=liandu2024/Open-Box` 不同 | 不改 `install.sh`；用新产物跑 `--offline --archive` 真机验证 |
| `docker/Dockerfile` / `compose.yaml` / entrypoint | 旧上游布局 | 与 526 一致；520 `entrypoint` 的 `openbox-tun` 排除规则已对齐 | 526 同 | 不改 Dockerfile/entrypoint；如镜像运行异常再定位 |
| 仓库发版工作流 | 462 无自研 `release-backend.yml` | 无 Docker job；`release` job 只合并 `.tar.gz/.ipk/.apk` 资产 | 526 Release 同时提供路由器包与 Docker 离线包（x64/arm64） | 在 `release-backend.yml` 增加 `docker`矩阵 job（needs prepare+package，qemu+buildx 支持 arm64），产出 artifact `openbox-docker-amd64/arm64`；`release` job 汇总到发布目录并自动被 `*.tar.gz`/`*.sha256` 上传；release notes 列出镜像资产与安装命令 |

## 2. 需要真机验证的格子

1. **本地静态/语法**：`sh -n` 新脚本与改动脚本；`git diff --check`；YAML 可解析且每个 `needs`/matrix 值有对应输出；模拟验证 build-package `meta.json` 带 40 位 `sourceCommit`（有/无 `GITHUB_SHA` 两种）。
2. **边界/拒绝**：用临时包 fixture 验证 `build-docker.sh` 拒绝版本/tag 不匹配、`EXPECTED_COMMIT` 不匹配、错误架构/非可执行/`sourceCommit` 缺失；`build-docker-archive.sh` 对错误入参/缺失产物失败且不覆盖旧产物。
3. **WSL Docker 真机（x64）**：用同版本完整发布包（至少包含 Go 静态 panel、sing-box/mihomo、meta/BUILD-INFO）构建 `open-box:<版本>`，导出 `open-box-<版本>-docker-linux-x64.tar.gz` + `.sha256`；`sha256sum -c`、`gzip -t`、`docker load -i` 后核对 `docker image inspect` 的 `Architecture=amd64`、镜像内 `/opt/open-box/docker/bin/entrypoint` 与当前 main 一致、`open-box version`；`docker run`（独立容器/卷）→ `/api/health` 200、`open-box password` 有输出、`nft list ruleset` 含 `table ip openbox_docker` 且 `OPENBOX_MASQUERADE=1`；`=0` 无该表；与 WSL 内已有 `open-box:0.1.526`（v0.1.526 原镜像）同口径对照，清理容器/临时产物后不破坏既有镜像。
4. **install.sh 离线链路**：在 WSL 用 `--offline --archive`（带新 `.sha256`）和 `--offline --image` 安装到隔离目录/网络，验证重复安装保留数据卷、安装脚本健康检查通过；若 WSL 网络不具备 LAN/ipvlan 条件，记录边界但不得用假结果代替构建/加载/启动验证。
5. **arm64 离线包**：在构建机/CI 上实际构建 `linux/arm64` 镜像并导出、`docker load` 后核对 `Architecture=arm64` 与 image config/entrypoint；x64 宿主仅做加载与元数据核对，不把“跨架构加载”写成 arm64 原生运行通过；最终以 release 工作流产出的 arm64 资产哈希与 `docker load`/inspect 佐证。
6. **发版项衔接**：跑 `release-backend.yml` 新版本后，从 GitHub Release 下载 Docker x64/arm64 `.tar.gz`/`.sha256` 再校验一次并确认 `docker/install.sh` 在线解析能找到（`update.sh.sha256` 存在 + 资产名匹配）；该步归发版项记录。

## 3. 实施与验证结果

（施工后按实际命令、输出、哈希、容器状态追加，不通过格显式标注失败/未执行及原因。）

## 4. 实施与验证结果（2026-12-28）

### 4.1 实现
- `scripts/build-docker.sh` 对齐上游 526：要求包内 `meta.json` 版本为 `vX.Y.Z`、`sourceCommit` 为 40 位十六进制（可用 `EXPECTED_COMMIT` 强制一致）；默认镜像 tag 自动取 `open-box:<版本去 v>` 并拒绝不匹配的显式 tag；保留 ELF 架构、`panelRuntime=go-static`、无 Node 目录、可执行位校验。
- `backend/packaging/build-package.sh` 的 `meta.json` 增加 `sourceCommit`：CI 优先取 `GITHUB_SHA`，本地回退 `git rev-parse HEAD`，校验长度 40 且仅十六进制；实际本地执行两次（设置 `GITHUB_SHA` 与不设置）均生成正确的 `sourceCommit=8b95626285ba2ccc977c5e3889747cac0f659b5b`（跳过内核的本地冒烟包 `v1.1.557`，1883 文件；装配/打包/OpenWrt 包步骤成功）。
- 新增 `scripts/build-docker-archive.sh`：校验并读取包内版本 → 调 `build-docker.sh`（透传 `EXPECTED_COMMIT`）→ 核对本机加载出的镜像 `Architecture` → `docker save | gzip -n` 导出 `<outdir>/open-box-<版本>-docker-linux-<x64|arm64>.tar.gz` → 生成同名 `.sha256` 并回验；异常时清理半成品。
- `.github/workflows/release-backend.yml` 新增 `docker-image` 矩阵 job（`amd64→x64`、`arm64→arm64`，needs prepare/package）：下载对应架构完整包 artifact，按 `build-docker.sh` 契约准备 `open-box-linux-<x64|arm64>.tar.gz` + `.sha256`，arm64 用 QEMU + Buildx；产出 artifact `openbox-docker-<amd64|arm64>`。`release` job 依赖它，汇总进发布目录，新增 `Verify Docker offline images`（校验 gzip、sha256、manifest RepoTags=`open-box:${version#v}`、config architecture）并把 `open-box-${version}-docker-linux-{x64,arm64}.tar.gz` 及同名 `.sha256` 随 `*.tar.gz`/`*.sha256` 上传 Release；release notes 增加镜像资产清单与 Docker 离线安装示例。
- `docker/bin/panel-env` 同步上游 526 内存档位（`<384MiB 48MiB/65`、`<768MiB 72MiB/75`、`<1152MiB 104MiB/75`、`<1536MiB 176MiB/100`、其余 `224MiB/100`）；`docker/README.md` 更新为自研 `v1.1.<N>` Release 命名、镜像 tag、离线构建/安装说明。`docker/install.sh`、`Dockerfile`、entrypoint 等未改（保持与 526 一致，仅 self 仓库地址）。

### 4.2 本地静态与边界验证
- `sh -n scripts/build-docker.sh scripts/build-docker-archive.sh backend/packaging/build-package.sh docker/bin/panel-env`、`bash -n` 新脚本、`bash -n` workflow 的 5 个新增/修改 run 块通过；PyYAML 解析 workflow 通过，`release.needs` 包含 `docker-image`，所有 `needs` 引用存在。
- `git diff --check -- . ':(exclude)scripts/kernels/**/*.patch'` 通过。
- `panel-env` 假 `/proc/meminfo` 边界实测：393215→`48MiB/65/128`、393216→`72MiB/75/128`、786431→`72MiB/75/128`、786432→`104MiB/75/128`、1179647→`104MiB/75/191`、1179648→`176MiB/100/192`、1572863→`176MiB/100/255`、1572864→`224MiB/100/256`（与上游 526 档位一致）。
- 拒绝路径（WSL 实跑）：tag 不匹配 `open-box:0.1.526` → rc=1 `Docker image tag ... does not match package v1.1.555`；`EXPECTED_COMMIT=000…` → rc=1 `Docker package sourceCommit missing or mismatched`；缺输入目录 rc=2；参数不足/架构非法 rc=1；均未产出新镜像/离线包。
- 发布后校验用的 Python 归档断言在本地生成的两个归档上均通过：x64 `open-box:1.1.555 amd64 OK`、arm64 `open-box:1.1.555 arm64 OK`。
- 为在发版前验证，输入使用已发布 `v1.1.555` 完整包（x64 本地副本、arm64 从 GitHub Release 下载）；因 555 早于本项尚无 `sourceCommit`，仅在测试副本的 `meta.json` 补 `sourceCommit=94e8ac13d3b69e5f2fc425292b9eed65692c5842`（并恢复测试副本缺失的 bin 可执行位）后重打包。镜像内 `docker/` 来自当前 main 工作树（含 520 entrypoint 与本次 526 `panel-env`/README）。

### 4.3 WSL2 Docker 真机验证（环境：Debian 13 trixie，Docker 26.1.5，WSL2）
- x64 构建导出：`EXPECTED_COMMIT=94e8ac… sh scripts/build-docker-archive.sh x64 …` 成功；`open-box-v1.1.555-docker-linux-x64.tar.gz` 大小 78,372,533 B，SHA256 `917e135121d518488d58e97aa1ab9523327ddd1d03b83df5786d0e51812b7f07`，同名 `.sha256` 回验 OK、`gzip -t` OK。另执行无 tag 参数的 `sh scripts/build-docker.sh x64 <release>`，成功按 `meta.json` 自动命名 `open-box:1.1.555`。
- arm64 构建导出：在 x64 宿主安装 `qemu-user-static`/`binfmt-support` 后，`sh scripts/build-docker-archive.sh arm64 …` 成功（运行 `docker/setup-buildx-action` 等效的 buildx 路径，`docker buildx build --load --platform linux/arm64`）；`open-box-v1.1.555-docker-linux-arm64.tar.gz` 大小 73,360,645 B，SHA256 `baf6d6a9f4b558ba66dc11494d9b026cc74bb01bc92b45d507df49154bd71087`，`.sha256` 回验 OK、`gzip -t` OK。**arm64 为 x64+QEMU 构建/加载验证，非原生 arm64 运行。**
- 离线归档 `docker load -i`：x64 加载为 `open-box:1.1.555`，`docker image inspect` 得 `arch=amd64 os=linux entry=["/sbin/tini","-g","--","/opt/open-box/docker/bin/entrypoint"]`，`Config.Env` 含 `OPENBOX_PLATFORM=container OPENBOX_ROOT=/opt/open-box TZ=Asia/Shanghai OPENBOX_MASQUERADE=1`；镜像内 entrypoint SHA256 `80ee6f0730b99946e0831a7d40b7b7828f861aa19f919b7685af96c33f9a2a7c` 与当前 main `docker/bin/entrypoint` 一致；镜像内 `panel-env` SHA256 `5ba5a7209d5b776551c37c7e39d412c829583e202c5adc14e721c2eb21d3f9c7` 与当前 main 文件一致。arm64 归档 `docker load -i` 后 inspect 得 `arch=arm64 os=linux`、entrypoint/env 同契约；用 `docker run --platform linux/arm64 --entrypoint sha256sum`（QEMU 用户态）核对镜像内 `panel-env` 哈希同为 `5ba5a720…f9c7`。
- x64 真机运行（`docker run -d --cap-add NET_ADMIN --cap-add NET_RAW --device /dev/net/tun --sysctl net.ipv4.ip_forward=1 --sysctl net.ipv4.conf.all.send_redirects=0 --sysctl net.ipv4.conf.default.send_redirects=0 --sysctl net.ipv4.conf.eth0.send_redirects=0 -e OPENBOX_MASQUERADE=1 open-box:1.1.555`）：共 30 次等待内 `curl -fsS http://127.0.0.1:$PORT/api/health` 返回 `{"dbPath":"/opt/open-box/data/openbox.sqlite","ok":true}`，`docker inspect` 健康状态 `healthy`；`docker exec … nft list table ip openbox_docker` 输出 `table ip openbox_docker { chain postrouting { type nat hook postrouting priority srcnat; policy accept; iif != 0 iifname != "openbox-tun" oifname "eth0" masquerade } }`。同镜像 `-e OPENBOX_MASQUERADE=0` 启动后 health 仍 200，`nft list table ip openbox_docker` 返回 `Error: No such file or directory`（无该表）。
- 与 `.5` v0.1.526 原版镜像对照（WSL 内已加载的 `open-box:0.1.526`，相同 Docker 参数/网络/`OPENBOX_MASQUERADE=1`）：health 同样 `{"dbPath":"/opt/open-box/data/openbox.sqlite","ok":true}`，`docker inspect` 健康状态 `healthy`，`table ip openbox_docker` 规则逐行一致（含 `iifname != "openbox-tun"`）；`docker exec … open-box password` 两边在新装未设密码时都返回退出码 3 且无输出（同上游 526 行为）；`open-box:1.1.555` 面板日志 `openbox-backend 启动 version=v1.1.555 listen=[::]:3036`，与 526 的 listening `[::]:3036` 一致。
- `docker/install.sh --offline --archive`（WSL Docker 26，`--driver ipvlan` + `--interface eth0 --subnet 172.26.208.0/20 --gateway 172.26.208.1 --ip 172.26.223.240 --port 3037`）：脚本完成 `.sha256` 校验、`Loaded image: open-box:1.1.555`、镜像架构校验、创建 ipvlan 网络；容器启动后在 `docker exec` 健康轮询 30 次内失败并自动清理失败容器（退出 rc=1）。容器日志明确为 `Set send_redirects=0 (eth0) in Compose`：上游 526 及本仓库 `docker/install.sh`/`compose.yaml` 只设置 `net.ipv4.conf.all/default.send_redirects=0` 与 `ip_forward=1`，没有设置 `net.ipv4.conf.eth0.send_redirects=0`，而 526 entrypoint 要求 `all/default/eth0` 三个 scope 都为 0；WSL Docker 26 的 eth0 继承默认值为 1。给 `docker run` 手工补 `--sysctl net.ipv4.conf.eth0.send_redirects=0` 后即通过（见上条）。**结论：离线镜像包构建/加载/手工运行通过；`install.sh --offline --archive` 在 WSL Docker 26 下未通过，属上游 526 既有安装脚本/entrypoint 前置条件缺口，非本次离线包导出缺陷；为保持与上游对齐，本次未改 `install.sh`/entrypoint/compose，留给后续是否统一修复的口径。**
- 测后清理：删除 `ob-docker-verify-*`/`ob-docker-debug-ipvlan` 等容器、ipvlan 网络 `ob-docker-verify-net`、测试镜像 `open-box:1.1.555` 与 dangling 测试层、临时卷目录 `/tmp/ob-docker-install-verify*`；WSL Docker 恢复基线镜像 `ob-test:1`（`d544a7ef64a8`）与 `open-box:0.1.526`（`95fbc5f627ab`），网络恢复 `bridge/host/none`，无残留测试容器。

### 4.4 待下一项（发版）验证
- 实际触发 `release-backend.yml` 生成新版本（含 Docker job 双架构）后，下载 Release 的 `open-box-<新版本>-docker-linux-x64.tar.gz`/`-arm64.tar.gz` 与 `.sha256`，复核 `docker load`/inspect/health 与 `docker/install.sh` 在线资产解析；届时把结果补记到本节与 STATUS。
