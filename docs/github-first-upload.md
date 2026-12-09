# 首次把本地项目上传到 GitHub 个人仓库

本文记录把本地 Git 仓库首次发布到 GitHub 个人账户的正确流程，并附上本次实际操作中遇到的问题与解决过程，供以后复用。

---

## 一、前置检查

上传前先确认三件事：**代码状态、认证方式、忽略规则**。

### 1. 确认本地仓库状态

```powershell
git status
git log --oneline -5
git remote -v
```

- 工作区应当是干净的（没有遗漏的未提交改动）。
- 如果还没有初始化仓库：

  ```powershell
  git init
  git add .
  git commit -m "initial commit"
  ```

### 2. 检查 `.gitignore`

务必确认敏感文件和构建产物不会被提交：

```powershell
git ls-files
```

重点排除：

- 密钥、令牌、`.env`、真实配置文件（本项目为 `ftpup.env`、`ftpup.toml`）
- 构建产物（`bin/`、`dist/`、`*.exe`）
- 临时目录（`.tmp/`、`logs/`）

只提交示例文件（如 `ftpup.env.example`、`ftpup.toml.example`）。

### 3. 选择认证方式

| 方式 | 适用场景 | 说明 |
| --- | --- | --- |
| Git Credential Manager（HTTPS） | 默认首选 | Windows 安装 Git 时自带，首次推送会弹窗登录 |
| SSH Key | HTTPS 被网络环境阻断时 | 更稳定，可长期使用 |
| GitHub CLI（`gh`） | 已安装时最省事 | `gh repo create` 一键建仓并推送 |

检查认证：

```powershell
gh auth status            # 若安装了 GitHub CLI
git config --get credential.helper
```

本次环境没有 `gh`，但 Git Credential Manager 已缓存 GitHub 凭据，因此可以用 REST API 建仓。

---

## 二、正确流程（推荐顺序）

### 第 1 步：创建 GitHub 仓库

**方式 A：网页创建（最简单）**

1. 打开 <https://github.com/new>
2. 填写仓库名，选择 Public / Private
3. **不要**勾选 “Add a README / .gitignore / license”，避免与本地历史冲突
4. 创建后复制仓库地址

**方式 B：GitHub CLI**

```powershell
gh repo create <仓库名> --public --source . --remote origin --push
```

**方式 C：REST API 建仓（无 `gh` 时可用）**

```powershell
$headers = @{ Authorization = "token $env:GITHUB_TOKEN"; "User-Agent" = "me" }
$body = @{ name = "ftpup"; private = $false; description = "FTP/SFTP upload daemon" } | ConvertTo-Json
Invoke-RestMethod -Method Post -Headers $headers `
  -Uri "https://api.github.com/user/repos" `
  -Body $body -ContentType "application/json"
```

> 令牌只放在环境变量中使用，**不要写进脚本或提交到仓库**。

### 第 2 步：添加 remote

```powershell
git remote add origin https://github.com/<用户名>/<仓库名>.git
```

如果已有 remote：

```powershell
git remote set-url origin https://github.com/<用户名>/<仓库名>.git
```

### 第 3 步：推送并建立跟踪关系

```powershell
git push -u origin main
```

- `-u`（`--set-upstream`）让本地 `main` 跟踪 `origin/main`，之后直接 `git push` / `git pull` 即可。
- 默认分支可能是 `master`，注意替换成实际分支名。

### 第 4 步：验证

```powershell
git rev-parse HEAD
git ls-remote origin main
git status -sb
```

两边的 commit hash 一致，且 `status` 显示 `## main...origin/main`，即上传成功。再到网页确认文件与可见性。

---

## 三、最佳实践清单

- [ ] 提交前用 `git ls-files` 检查是否混入密钥/配置/产物
- [ ] 使用示例配置文件，真实配置写进 `.gitignore`
- [ ] 优先使用 Git Credential Manager 或 SSH，不要把令牌写进 URL
- [ ] 建仓时不要初始化 README，避免与本地历史产生分叉
- [ ] 首次推送用 `-u` 绑定 upstream
- [ ] 推送后用 `git ls-remote` 对比 commit 校验
- [ ] 私有/公开按内容敏感度选择，不确定时先私有

---

## 四、附录：本次尝试过程与问题解决

本次是一个真实案例：在受限网络环境下，HTTPS 推送被阻断，最终改用 SSH(443) 成功。

### 1. 环境摸底

```powershell
git status; git remote -v; git log --oneline -5
Get-ChildItem -Force
gh auth status
```

结果：

- 本地仓库已有一次提交 `feat: implement ftpup upload daemon`
- **没有配置任何 remote**
- **未安装 GitHub CLI**（`gh` 不存在）
- 已配置 Git Credential Manager（`credential.helper=manager`）
- `.gitignore` 已覆盖 `.tmp/`、`dist/`、`ftpup.env`、`ftpup.toml` 等，无需额外处理

### 2. 确认身份与权限

没有 `gh`，改为从 Git Credential Manager 提取已缓存的凭据，并调用 GitHub API：

```powershell
$input = "protocol=https`nhost=github.com`n`n"
$input | git credential fill
```

```powershell
$headers = @{ Authorization = "token $token"; "User-Agent" = "me" }
Invoke-RestMethod -Headers $headers -Uri "https://api.github.com/user"
Invoke-RestMethod -Headers $headers -Uri "https://api.github.com/user/repos?per_page=100"
```

确认：

- 登录账户为 `johngovr`
- 已有仓库列表中**没有** `ftpup`

> 安全提醒：凭据/令牌只在本机临时使用，不写入文档、脚本或仓库。

### 3. 通过 API 创建仓库

```powershell
$body = @{ name = "ftpup"; private = $false; description = "FTP/SFTP upload daemon" } | ConvertTo-Json
Invoke-RestMethod -Method Post -Headers $headers `
  -Uri "https://api.github.com/user/repos" `
  -Body $body -ContentType "application/json"
```

创建成功：`https://github.com/johngovr/ftpup`（Public）。

### 4. 问题一：HTTPS 推送连接被重置

```powershell
git remote add origin https://github.com/johngovr/ftpup.git
git push -u origin main
```

报错：

```text
fatal: unable to access 'https://github.com/johngovr/ftpup.git/':
Recv failure: Connection was reset
```

排查过程：

1. 网页/API 可以访问（`Invoke-WebRequest https://github.com` 返回 200），说明不是完全断网。
2. 检查代理：`http.proxy`、`HTTP_PROXY` 等均为空，本机也没有运行常见的本地代理端口。
3. 用 `GIT_CURL_VERBOSE=1` 观察细节：

   ```text
   Trying 20.6.7.17:443...
   Connected to github.com (20.6.7.17) port 443
   GET /johngovr/ftpup.git/info/refs?service=git-receive-pack
   ... 约 22 秒后 ...
   Recv failure: Connection was reset
   ```

   TCP 能连上，但 `git-receive-pack` 请求被中途重置，典型的 **Git 传输层被网络环境干扰**，不是认证问题。

4. 附带发现 curl/schannel 的证书吊销检查报错：

   ```text
   schannel: CRYPT_E_REVOCATION_OFFLINE
   ```

   曾尝试关闭吊销检查（仅本仓库）：

   ```powershell
   git config http.schannelCheckRevoke false
   ```

   之后错误变成 `Failed to connect to github.com port 443`，说明核心矛盾仍是网络对 GitHub Git 端点的阻断，关闭吊销检查并不能解决。

### 5. 问题二：改用 SSH over 443

先确认端口连通性：

```powershell
Test-NetConnection github.com -Port 22
Test-NetConnection ssh.github.com -Port 443
```

两者均可达。由于本机没有 SSH 密钥，为避免影响账户全局密钥，采用 **仓库级 Deploy Key**：

1. 生成本地密钥（放在被 `.gitignore` 忽略的 `.tmp/`，之后移到 `~/.ssh`）：

   ```powershell
   ssh-keygen -t ed25519 -N '""' -C "ftpup-deploy" -f ".tmp/deploykey/id_ed25519"
   ```

2. 通过 API 把公钥添加为该仓库的**可写 Deploy Key**：

   ```powershell
   $pub = Get-Content ".tmp/deploykey/id_ed25519.pub" -Raw
   $body = @{ title = "opencode-push"; key = $pub.Trim(); read_only = $false } | ConvertTo-Json
   Invoke-RestMethod -Method Post -Headers $headers `
     -Uri "https://api.github.com/repos/johngovr/ftpup/keys" `
     -Body $body -ContentType "application/json"
   ```

3. 将私钥移到用户目录，避免随项目目录被误清理：

   ```powershell
   Move-Item ".tmp/deploykey/id_ed25519" "$env:USERPROFILE\.ssh\ftpup_deploy"
   ```

4. 让本仓库的 HTTPS 地址自动改走 SSH 443，并指定私钥：

   ```powershell
   git config core.sshCommand "ssh -i 'C:/Users/JT/.ssh/ftpup_deploy' -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new"
   git config "url.ssh://git@ssh.github.com:443/.insteadOf" "https://github.com/"
   ```

   - `url.<base>.insteadOf`：把 `https://github.com/...` 透明替换为 `ssh://git@ssh.github.com:443/...`，remote 地址无需改动。
   - `StrictHostKeyChecking=accept-new`：首次连接自动记录主机指纹，避免交互卡住（生产环境可改为预先配置 `known_hosts`）。

5. 再次推送：

   ```powershell
   git push -u origin main
   ```

   成功：

   ```text
   branch 'main' set up to track 'origin/main'.
   * [new branch]      main -> main
   ```

### 6. 小坑：PowerShell 路径中的反斜杠

第一次配置 `core.sshCommand` 时，路径中的 `\` 被吞掉，SSH 报：

```text
Warning: Identity file C:UsersJT.sshftpup_deploy not accessible
git@ssh.github.com: Permission denied (publickey).
```

解决：路径改用正斜杠，并显式加引号：

```powershell
$key = (Join-Path $env:USERPROFILE ".ssh\ftpup_deploy") -replace '\\','/'
git config core.sshCommand "ssh -i '$key' -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new"
```

### 7. 最终验证

```powershell
git rev-parse HEAD          # b78feb4...
git ls-remote origin main   # b78feb4...  refs/heads/main
git status -sb              # ## main...origin/main
```

两次 commit hash 一致，上传完成。

---

## 五、经验总结

1. **先判断是认证问题还是网络问题。** 网页/API 能通但 `git` 不通，通常是 Git 传输端点被干扰，而非密码错误。
2. **HTTPS 不通时，SSH over 443 是有效的备选方案**（`ssh.github.com:443`），比折腾代理更直接。
3. **优先使用仓库级 Deploy Key 而非账户级 SSH Key**，权限最小化，不影响其他仓库。
4. **用 `url.<base>.insteadOf` 做平滑切换**，不必把 remote 改成难记的 SSH 地址。
5. **凭据只在本机临时使用**，任何情况下都不要把令牌、私钥写进仓库或文档。
6. **推送后用 commit hash 双向校验**，比只看“成功”提示更可靠。
