# 生产发布与回退

所有产品修改在开发分支完成。仅从 GitHub 快进拉取。现有 VPS 目录固定为 `/www/wwwroot/hongguo`，www 管理 Git，单实例 Compose 项目名为 hgweb，运行镜像为 hgweb:phase1。开发任务不得直接连接生产。保留现有 data 和 cache 命名卷。禁止清空卷、重置工作区或在服务器编辑源码。

## 启用前由管理员完成

1. 先合并并核对迁移版本。保护 main，要求通过 PR、cloud-checks 和 compose-verify。GitHub 环境 `production` 仅允许 main 分支，指定 bitwaters 审批。个人仓库允许本人审批自己的运行。检查 Actions 权限和最新提交，尤其核对工作流、Compose 和 Dockerfile。
2. 从可信管理终端准备全新、仅供发布的 SSH 身份。不要上传现有管理员密钥。使用独立非 root 用户，不加入 docker 组，不授予普通 shell、密码登录、转发或通用 sudo 权限。通过独立可信渠道核对 SSH 主机公钥。
3. 由管理员将已审核的 Git 版本快进拉到干净检出，核对 SHA。首次启用和更换受限入口时，用该提交中的 `scripts/deploy/gate.py` 安装到仓库外的 `/usr/local/sbin/hgweb-release`，属主 root，模式 0755。入口变更必须单独审核。可用下列命令从指定版本提取，避免执行工作区里的未提交脚本。

```bash
set -euo pipefail
cd /www/wwwroot/hongguo
: "${REVIEWED_SHA:?set the full approved main SHA}"
test -z "$(runuser -u www -- git status --porcelain)"
runuser -u www -- git pull --ff-only origin main
test "$(runuser -u www -- git rev-parse HEAD)" = "$REVIEWED_SHA"
stage=$(mktemp)
trap 'unlink "$stage"' EXIT
runuser -u www -- git show "$REVIEWED_SHA:scripts/deploy/gate.py" > "$stage"
install -o root -g root -m 0755 "$stage" /usr/local/sbin/hgweb-release
```

4. 若部署用户为 `hgweb_release`，只给该身份配置下列无参数命令。通过主机配置管理和 visudo 验证。账户与 SSH 设置属于主机权限配置，不能写入项目源码。受限入口仍有影响生产的能力，必须保护私钥和主分支。

```text
hgweb_release ALL=(root) NOPASSWD: /usr/local/sbin/hgweb-release ""
```

专用公钥的 authorized_keys 选项示例，公钥由管理员提供，建议由 root 管理该文件。

```text
restrict,command="sudo -n /usr/local/sbin/hgweb-release" ssh-ed25519 <PUBLIC_KEY> hgweb-release
```

5. 在 GitHub 的 Settings → Environments → production 录入五个 Environment secrets。不要写进仓库、普通 PR、聊天或 Cloud 环境。

| 名称 | 内容 |
| --- | --- |
| VPS_HOST | 主机名或 IPv4，不带协议 |
| VPS_PORT | SSH 端口 |
| VPS_USER | 上述非 root 专用用户 |
| VPS_SSH_PRIVATE_KEY | 专用自动化私钥的完整多行内容 |
| VPS_KNOWN_HOSTS | 已独立验证的主机公钥记录，非标准端口使用 [host]:port 格式 |

入口使用固定目录，无远端任意路径参数。连接端仅发送一行操作、提交和回退镜像 ID。主机只执行已安装的受限入口，拒绝不符合格式的指令。

## 操作与演练

在 GitHub Actions → Production → Run workflow 选择 main。核对触发者和 SHA 再审批。合并或推送不会自动上线。

- **preflight** 为默认选项。核验干净工作区、来源、当前镜像、服务和远端 main。记录当前提交、当前镜像和 previous 镜像 ID。不会执行拉取或重建。
- **deploy** 重新执行该 SHA 的 CI，通过后才可发布。锁定发布进程，验证上游 SHA，拒绝非快进、数据库初始化和编排等敏感变更。构建后记录原镜像，更新 API 并运行带公开元数据的在线检查。失败尝试恢复原镜像，复验本地 API 并保留失败状态。若镜像相同只执行检查。
- **rollback** 先运行 preflight，向 previous_image 填入刚核验的完整 `sha256:…` 镜像 ID。仅可回到上次保留的版本。回退后 Git 仍指向已拉取的提交，运行镜像以实际 ID 为准。再次 preflight 并确认服务健康与数据可读。要恢复已验证版本，可以用新的 previous ID 再次回退。
- 首次发布前确保备份可用。选用不涉及数据迁移且能生成不同镜像的版本演练，在受控窗口核对原设备历史和收藏，分别记录发布、回退、恢复的运行链接和镜像 ID。敏感配置和数据库变更应走单独备份、兼容性评审与恢复演练。
- Git 快进后若构建失败，原容器继续运行，修复必须回到开发分支。网络中断、强制取消、磁盘故障或恢复失败时需管理员核对当前健康、实际运行镜像和 `hgweb:rescue`。不要删除卷或盲目重试。镜像回退不恢复数据库。
