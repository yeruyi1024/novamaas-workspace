# NovaMaaS 构建、打包与镜像发布

本项目基于 QuantumNous/new-api `v1.0.0-rc.26`，完整来源记录见仓库根目录 `UPSTREAM.md`。实际工作流为 `.github/workflows/build.yml`。上游工作流保存在 `.github/upstream-workflows/` 供参考。

## 自动构建

| 触发方式 | 检查与打包 | 容器镜像 |
| --- | --- | --- |
| 向 `main` 新建或更新 PR | 相同检查；不打包 | 不构建、不发布 |
| PR 合并产生 `main` 推送 | Go vet/build/test、前端类型检查和测试；Linux amd64/arm64 打包与启动验证 | GitHub 托管 runner 发布 GHCR amd64/arm64 与多架构镜像；self-hosted runner 独立构建并发布腾讯云 CCR amd64 镜像；标签使用 `build_<UTC 合并时间>_<架构>` |
| 直接推送 `main` | 只执行源码检查；不打包 | 不构建、不发布 |
| 关闭但未合并 PR | 跳过 | 不构建、不发布 |
| Actions 页面手动运行 | 只执行源码检查；不打包 | 不构建、不发布 |
| 发布 Release 或推送 Git Tag | 不触发此工作流 | 不构建、不发布 |

收到 `main` 的推送事件后，工作流通过 GitHub API 核对推送的提交 SHA 是否为本仓库一个已合并到 `main` 的 PR 的合并提交，并将该 PR 的合并时间传给各发布任务。

构建使用上游 Dockerfile 中固定的 Bun `1.4.0` 和 Go `1.26.1`，执行 `bun install --frozen-lockfile`，保留 `go.mod`、`go.sum` 与 `web/bun.lock`。GHCR 的两种架构分别使用 GitHub 的原生 Linux runner；腾讯云 CCR 的 amd64 镜像使用带有 `self-hosted`、`Linux`、`X64`、`novamaas-image` 标签的自托管 runner。

self-hosted 任务使用 Runner 本机的 Git、Docker 和 Buildx，通过 Shell 拉取准确的合并提交并执行构建，不下载外部 Action 仓库。Git 拉取固定使用 HTTP/1.1、单次 120 秒超时和最多三次退避重试。Docker driver 继续复用主机的基础镜像与构建缓存，并为 Go 依赖下载传入 `GOPROXY=https://goproxy.cn,direct`；GitHub 托管构建继续使用 Dockerfile 的默认 `https://proxy.golang.org,direct`。

前端编译进 Go 可执行文件。只有 PR 成功合并到 `main` 后，CI 才会运行容器，验证版本号、`/api/status` 及首页响应。GitHub 托管 runner 从已验证的 amd64/arm64 镜像提取二进制文件打包，并将两种架构发布为一个 GHCR 多架构镜像；self-hosted runner 单独构建、验证 amd64 镜像并直接推送腾讯云 CCR。安装包包含 `new-api`、许可证、署名、来源记录、版本及 `BUILD-INFO.txt`；镜像中的许可和来源文件位于 `/licenses`。

GHCR 发布后，两个新的原生架构 runner 会按多架构镜像 digest 匿名拉取各自架构，核对源码提交、运行版本、API 状态和首页。腾讯云 CCR 镜像在 self-hosted runner 上通过同样的启动检查后直接推送，并校验远端 digest。

## 下载与运行安装包

进入 [GitHub Actions](https://github.com/yeruyi1024/novamaas-workspace/actions/workflows/build.yml)，打开 PR 合并触发的成功构建，在 Artifacts 中下载 `package-linux-amd64` 或 `package-linux-arm64`。构建产物保留 30 天。

将 Artifact ZIP 解压后，在包含 `.tar.gz` 和 `.sha256` 的目录执行：

```bash
sha256sum -c novamaas-*.tar.gz.sha256
tar -xzf <与你系统架构匹配的安装包.tar.gz>
cd <解压后的安装包目录>
./new-api --version
./new-api --port 3000
```

访问 `http://localhost:3000` 完成初始化。二进制直接运行时，数据库默认保存在当前工作目录，升级前应备份数据。

## 使用容器镜像

GHCR 多架构镜像地址为 `ghcr.io/yeruyi1024/novamaas-workspace`。腾讯云的 Linux amd64 镜像地址为 `ccr.ccs.tencentyun.com/nova-proj/nova-maas`，它由 self-hosted runner 独立构建，并非从 GHCR 复制。PR 合并时间会格式化为 UTC `YYYYMMDDTHHMMSSZ`；GHCR 单架构标签分别为 `build_<时间戳>_amd64` 和 `build_<时间戳>_arm64`，多架构标签为 `build_<时间戳>_multiarch`，腾讯云 CCR 标签为 `build_<时间戳>_amd64`。同一次合并的所有镜像共享时间戳，重跑不会产生新标签。工作流不写入 `latest` 或 `main`。

在仓库首页右侧点击 **Packages → novamaas-workspace**，或直接打开 [镜像列表](https://github.com/yeruyi1024/novamaas-workspace/pkgs/container/novamaas-workspace)。选择一个版本即可查看标签、digest、架构和拉取命令。CI 运行详情中 **Publish multi-arch image** 的 Summary 也会输出固定引用。

下面展示标签格式；先将 `YYYYMMDDTHHMMSSZ` 替换为 CI Summary 或 Packages 中的实际 UTC 合并时间戳：

```bash
NOVAMAAS_IMAGE=ghcr.io/yeruyi1024/novamaas-workspace:build_YYYYMMDDTHHMMSSZ_multiarch
docker buildx imagetools inspect "$NOVAMAAS_IMAGE"
docker pull "$NOVAMAAS_IMAGE"
docker run --rm "$NOVAMAAS_IMAGE" --version
docker run -d --name novamaas --restart unless-stopped \
  -p 3000:3000 \
  -e TZ=Asia/Shanghai \
  -v novamaas-data:/data \
  "$NOVAMAAS_IMAGE"
```

Tag 是可由维护者重新指向的名称。需要锁定确切镜像内容时，使用 `ghcr.io/yeruyi1024/novamaas-workspace@sha256:<digest>`；`docker buildx imagetools inspect` 会显示 digest。发布新版本时请使用新 Tag，不要移动已有发行标签。

CI 通过仓库自动提供的 `GITHUB_TOKEN` 和 `packages: write` 权限发布到 GHCR。GHCR 新建包可能默认是私有的；维护者需在包的 **Package settings → Change visibility** 中设为 **Public**，匿名用户才能拉取。公开源码仓库和容器包的可见性是分别管理的。

### 配置腾讯云 CCR 凭据

`ccr.ccs.tencentyun.com` 是腾讯云容器镜像服务个人版的默认域名。先在腾讯云容器镜像服务控制台初始化或重置个人版固定登录密码，并确认 `nova-proj` 命名空间及 `nova-maas` 仓库允许该账号推送。这里需要的是 Docker Registry 登录凭据，不是腾讯云 API 的 SecretId/SecretKey。

在 GitHub 仓库中打开 **Settings → Secrets and variables → Actions → Secrets → New repository secret**，添加：

- `TENCENT_CCR_USERNAME`：腾讯云账号 ID，即执行 `docker login ccr.ccs.tencentyun.com` 时使用的用户名。
- `TENCENT_CCR_PASSWORD`：腾讯云容器镜像服务个人版初始化或重置得到的固定登录密码。

不要把真实账号或密码写进工作流、提交记录或普通 GitHub Variables。工作流确认 `main` 推送的提交来自已合并的 PR，并通过源码检查后，由 self-hosted CCR 发布任务读取这两个 Secret。

腾讯云 CCR 的认证服务要求仓库 scope，而通用 `docker login` 会先发送不带 scope 的探测请求并收到 `no scope specify`。工作流因此将 Secret 写入该任务专用的 `$RUNNER_TEMP` Docker 凭据目录，由后续 `docker push` 或 Buildx 命令按目标仓库申请 scoped token，避免凭据落入 self-hosted 用户的默认 Docker 配置。若这些实际操作返回 `insufficient scope` 或 `unauthorized`，请重新核对账号 ID、个人版固定登录密码，以及 `nova-proj/nova-maas` 的读写权限。

## 发布新版本

PR 合并镜像使用 `build_<UTC 合并时间>_<架构>` 标签，并继续在 OCI revision 标签、应用版本和 `BUILD-INFO.txt` 中记录完整提交 SHA。直接推送 `main`、发布 GitHub Release、推送 Git Tag 或手动执行工作流都不会构建或发布容器镜像；正式 Release 应使用独立的版本标签方案，不复用 `build_*`。需要发布代码变更时，应通过 PR 合并到 `main`。CI 不会替你创建 Release、改写 Release 正文或自动合入上游新版本。

## 本地从源码构建

```bash
git clone https://github.com/yeruyi1024/novamaas-workspace.git
cd novamaas-workspace
docker build -t novamaas:local .
docker run --rm novamaas:local --version
```

需要直接构建二进制时，安装上述 Bun/Go 版本并执行：

```bash
make build-web
GOWORK=off make test
GOWORK=off CGO_ENABLED=0 GOEXPERIMENT=greenteagc go build \
  -ldflags "-s -w -X github.com/QuantumNous/new-api/common.Version=$(cat VERSION)" \
  -o new-api .
```
