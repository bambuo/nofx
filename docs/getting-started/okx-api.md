# OKX API 配置指南

本文介绍如何创建并配置用于 NOFX 的 OKX API 密钥。

## 创建 API 密钥

1. 登录 [OKX 账户](https://www.okx.com/join/1865360)。
2. 进入 **账户** → **API**。
3. 点击 **创建 API 密钥**。
4. 用途选择 **交易**。
5. 完成双重验证。
6. 为密钥命名，例如“NOFX Trading”。

## 配置 API 权限

- ✅ **读取**：必需。
- ✅ **交易**：交易必需。
- ❌ **提现**：出于安全考虑应保持关闭。

## 口令（Passphrase）

OKX 除 API Key 和 Secret Key 外还要求设置口令：

1. 创建 API 时设置一个高强度口令。
2. 安全保存口令，配置 NOFX 时需要使用。

## IP 白名单（推荐）

1. 在 API 密钥上点击 **编辑**。
2. 启用 **IP 白名单**。
3. 添加服务器 IP 地址。
4. 保存修改。

## 保存密钥

创建完成后会得到：

- **API Key**：`xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx`
- **Secret Key**：`xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`
- **Passphrase**：创建时设置的口令

⚠️ **重要：** Secret Key 只显示一次，请立即安全保存。

## 在 NOFX 中配置

1. 打开 NOFX 管理界面（http://localhost:3000）。
2. 进入 **交易所配置**。
3. 启用 **OKX**。
4. 填写 API Key、Secret Key 和 Passphrase。
5. 保存配置。

## 故障排查

| 错误 | 解决方法 |
| --- | --- |
| `Invalid API key` | 检查 API Key 是否正确 |
| `Invalid signature` | 检查 Secret Key 和 Passphrase 是否正确 |
| `IP not whitelisted` | 将服务器 IP 加入白名单，或关闭 IP 限制 |
| `Permission denied` | 在 API 权限中启用交易 |

## 安全建议

- 不要泄露 API 密钥或口令。
- 使用 IP 白名单。
- 不要启用提现权限。
- 为不同应用创建独立密钥。
- 定期轮换 API 密钥。
