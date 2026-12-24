# 币安 API 配置指南

本文介绍如何创建并配置用于 NOFX 的币安 API 密钥。

## 创建 API 密钥

1. 登录[币安账户](https://www.binance.com)。
2. 进入 **账户** → **API 管理**。
3. 点击 **创建 API**。
4. 选择 **系统生成** 的 API 密钥类型。
5. 完成双重验证。
6. 为密钥命名，例如“NOFX Trading”。

## 配置 API 权限

启用以下权限：

- ✅ **允许读取**：必需。
- ✅ **允许合约交易**：交易必需。
- ❌ **允许提现**：出于安全考虑应保持关闭。

## IP 白名单（推荐）

为提高安全性：

1. 点击 **编辑限制**。
2. 选择 **仅允许受信任 IP 访问**。
3. 添加运行 NOFX 的服务器 IP 地址。
4. 保存修改。

## 保存密钥

创建完成后会显示：

- **API Key**：`xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`
- **Secret Key**：`xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`

⚠️ **重要：** Secret Key 只会显示一次，请立即安全保存。

## 在 NOFX 中配置

1. 打开 NOFX 管理界面（http://localhost:3000）。
2. 进入 **交易所配置**。
3. 启用 **Binance**。
4. 填写 API Key 和 Secret Key。
5. 保存配置。

## 故障排查

| 错误 | 解决方法 |
| --- | --- |
| `Invalid API-key` | 检查 API Key 是否正确 |
| `Signature verification failed` | 检查 Secret Key 是否正确 |
| `IP not whitelisted` | 将服务器 IP 加入白名单，或关闭 IP 限制 |
| `Futures not enabled` | 在 API 权限中启用合约交易 |

## 安全建议

- 不要向任何人泄露 API 密钥。
- 使用 IP 白名单。
- 不要启用提现权限。
- 为不同应用创建独立 API 密钥。
- 定期轮换 API 密钥。
