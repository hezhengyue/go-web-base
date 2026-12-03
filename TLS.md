# TLS.md — 内置 HTTPS 与证书

## 1. 默认行为

`TLS_MODE=true` 时，程序启动会检查：

```text
<AppDir>/data/certs/server.crt
<AppDir>/data/certs/server.key
```

不存在、损坏、私钥与证书不匹配、已过期、24 小时内到期、算法不是 ECDSA P-256、主机名或 IP 集合变化时，自动重新生成一对新证书。有效则复用，不重复签发。

证书完全由 Go 标准库生成，不调用 OpenSSL、PowerShell 或系统证书工具。

## 2. 证书内容

| 项 | 值 |
| --- | --- |
| 算法 | ECDSA P-256 |
| 类型 | 自签服务器证书 |
| 有效期 | 10 年 |
| KeyUsage | DigitalSignature、KeyEncipherment |
| ExtKeyUsage | ServerAuth |
| DNS SAN | `localhost`、本机主机名 |
| IP SAN | 所有启用网卡上的有效单播地址，含 `127.0.0.1` / `::1` |

排除未指定地址、链路本地地址和组播地址。加入回环地址是为了让 `https://127.0.0.1:24443` 和 `https://localhost:24443` 都不会出现主机名不匹配；自签证书本身仍会触发“不受信任”警告。

## 3. 访问地址

启动日志会列出所有可用地址：

```text
https://127.0.0.1:24443
https://localhost:24443
https://10.0.0.20:24443
https://192.168.1.20:24443
```

监听 `0.0.0.0` 或 `::` 时展开为 `127.0.0.1`、`localhost` 加所有非回环网卡 IP。监听具体 IP 时只打印该 IP。

浏览器打开后出现证书警告，是因为证书是自签的，不是域名/主机名错误。确认继续即可；如果要消除警告，把 `server.crt` 导入操作系统或浏览器的信任根（见第 6 节）。

## 4. 什么时候会重签

- 证书或私钥不存在。
- 文件损坏、PEM 无法解析、证书与私钥不匹配。
- 当前时间早于 `NotBefore` 或晚于 `NotAfter`。
- 距离到期不足 24 小时。
- 公钥不是 ECDSA P-256。
- DNS SAN 集合与当前 `localhost` + 主机名不一致。
- IP SAN 集合与当前网卡地址不一致，例如 DHCP 换了地址、插拔网卡、VPN 上线。

重签使用临时文件写入后替换。Windows 上如果目标文件被占用，会先删除再重命名；极短的窗口内崩溃，下次启动会看到不匹配并重新生成。

## 5. 私钥权限

- Linux：`0600`。
- Windows：`icacls` 移除继承，只授予：
  - `NT AUTHORITY\SYSTEM`
  - `BUILTIN\Administrators`
  - `NT AUTHORITY\LocalService`（服务账号）
  - 生成证书的当前用户（保证前台运行再次启动能读取）

证书本身是公钥材料，Linux `0644`；服务安装后 `data/` 整体归 `goweb` 所有。

## 6. 信任自签证书

只在明确知道这是自己的服务时操作，不要关闭浏览器的全局证书校验。

### Windows

管理员 PowerShell：

```powershell
Import-Certificate -FilePath C:\GoWeb\data\certs\server.crt `
  -CertStoreLocation Cert:\LocalMachine\Root
```

导入后重启浏览器。删除时在 `certlm.msc → 受信任的根证书颁发机构 → 证书` 中按名称找到并删除。

### Linux（Debian/Ubuntu）

```bash
sudo cp /opt/goweb/data/certs/server.crt /usr/local/share/ca-certificates/goweb.crt
sudo update-ca-certificates
```

### Linux（RHEL/Rocky/Alibaba Cloud Linux）

```bash
sudo cp /opt/goweb/data/certs/server.crt /etc/pki/ca-trust/source/anchors/goweb.crt
sudo update-ca-trust
```

Firefox 使用自己的证书库，可能仍需在设置中单独导入。

### macOS

```bash
sudo security add-trusted-cert -d -r trustRoot \
  -k /Library/Keychains/System.keychain /opt/goweb/data/certs/server.crt
```

## 7. TLS_MODE=false 与反向代理

关闭内置 HTTPS 后，程序只监听 HTTP。`production + TLS_MODE=false` 仍会设置 Secure Cookie，因此必须由 HTTPS 反向代理对外服务，否则浏览器不会回传 Session Cookie。

推荐让反向代理和应用在同一台机器，代理访问 `127.0.0.1:24443`：

```nginx
server {
    listen 443 ssl;
    server_name gw.example.com;

    ssl_certificate     /etc/nginx/tls/fullchain.pem;
    ssl_certificate_key /etc/nginx/tls/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:24443;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
    }
}
```

Caddy：

```caddy
gw.example.com {
    reverse_proxy 127.0.0.1:24443
}
```

注意：

- 可信代理固定为回环地址 `127.0.0.1/32`、`::1/128`。只有直连对端是回环地址时，程序才采信 `X-Forwarded-For`。
- 如果反向代理在另一台机器，当前版本不会信任它转发的客户端 IP；登录白名单、限流键都会看到代理 IP。需要这种拓扑时，改 `internal/config/config.go` 的 `DefaultTrustedProxyCIDRs` 并重新构建。
- 反向代理到应用的这一段可以是 HTTP，但对外必须是 HTTPS；否则 Secure Cookie 不会工作。

## 8. 故障排查

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| 浏览器提示 `NET::ERR_CERT_AUTHORITY_INVALID` | 自签证书不在信任库 | 确认继续，或按第 6 节导入 |
| 提示主机名不匹配 | 访问了证书生成后新增/变化的 IP | 重启程序触发重签，或改用已列出的地址 |
| 启动报 `ensure TLS certificate` | 目录不可写、磁盘满、ACL 拒绝 | 检查 `data/certs` 权限与磁盘 |
| 服务启动后 HTTPS 失败 | 安装时以 root 生成，服务账号读不到私钥 | 重新执行 `service install`，或检查 `data/` 所有权/ACL |
| 改 `TLS_MODE=false` 后登录反复跳登录页 | 生产环境 Secure Cookie 走了 HTTP | 加 HTTPS 反向代理，或临时用 `APP_ENV=dev` 本机调试 |
