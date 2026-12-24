# Bybit API 配置指南

本文介绍如何创建并配置用于 NOFX 的 Bybit API 密钥。

## 创建 API 密钥

1. 登录 [Bybit 账户](https://partner.bybit.com/b/83856)。
2. 进入 **账户与安全** → **API 管理**。
3. 点击 **创建新密钥**。
4. 选择 **系统生成的 API 密钥**。
5. 完成双重验证。
6. 为密钥命名，例如“NOFX Trading”。

## 配置 API 权限

启用以下权限：

- ✅ **读写**：交易必需。
- ✅ **合约**：期货和永续合约交易必需。
- ❌ **提现**：出于安全考虑应保持关闭。

## IP 白名单（推荐）

1. 在 API 密钥上点击 **编辑**。
2. 将服务器 IP 地址加入白名单。
3. 保存修改。

## 保存密钥

创建完成后会显示：

- **API Key**：`xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`
- **API Secret**：`xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`

⚠️ **重要：** API Secret 只会显示一次，请立即安全保存。

## 在 NOFX 中配置

1. 打开 NOFX 管理界面（http://localhost:3000）。
2. 进入 **交易所配置**。
3. 启用 **Bybit**。
4. 填写 API Key 和 API Secret。
5. 保存配置。

## 故障排查

| 错误 | 解决方法 |
| --- | --- |
| `Invalid API key` | 检查 API Key 是否正确 |
| `Signature error` | 检查 API Secret 是否正确 |
| `IP not allowed` | 将服务器 IP 加入白名单 |
| `Permission denied` | 启用合约交易权限 |

## 安全建议

- 不要向任何人泄露 API 密钥。
- 使用 IP 白名单。
- 不要启用提现权限。
- 为不同应用创建独立 API 密钥。
- 定期轮换 API 密钥。
