# Aster DEX API Wallet 配置指南

本文介绍如何创建并配置用于 Aster DEX 安全交易的 API Wallet。

## 为什么使用 API Wallet

- ✅ **兼容币安 API 习惯**：便于从币安迁移。
- ✅ **独立交易钱包**：提高资金安全性。
- ✅ **访问可撤销**：可随时停用。
- ✅ **较低手续费**：提供有竞争力的交易费率。

## 前置条件

- Web3 钱包（MetaMask、WalletConnect 等）。
- 受支持 EVM 链上的资金，例如 Ethereum、BSC、Polygon 等。

## 第一步：注册 Aster DEX

1. 打开 [Aster DEX](https://www.asterdex.com/en/referral/fdfc0e)。
2. 连接 Web3 钱包。
3. 按页面要求完成验证。

## 第二步：创建 API Wallet

1. 打开 [Aster API Wallet](https://www.asterdex.com/en/api-wallet)。
2. 连接主钱包。
3. 点击 **创建 API Wallet**。
4. 在钱包中批准交易。

## 第三步：保存 API Wallet 凭证

创建完成后立即保存：

| 字段 | 说明 |
| --- | --- |
| **User Address** | 主钱包地址 |
| **Signer Address** | API Wallet 地址 |
| **Private Key** | API Wallet 私钥 |

⚠️ **重要：** 私钥只显示一次，请安全保存。

## 第四步：在 NOFX 中配置

1. 打开 NOFX 管理界面（http://localhost:3000）。
2. 进入 **交易所配置**。
3. 启用 **Aster DEX**。
4. 填写：
   - **User**：主钱包地址，保留 `0x`。
   - **Signer**：API Wallet 地址，保留 `0x`。
   - **Private Key**：API Wallet 私钥，移除 `0x` 前缀。
5. 保存配置。

## 配置示例

```text
User:        0xYOUR_MAIN_WALLET_ADDRESS
Signer:      0xYOUR_API_WALLET_SIGNER_ADDRESS
Private Key: your_api_wallet_private_key_without_0x
```

## 充值资金

1. 向 Aster DEX 充入受支持资产。
2. 将资产转入交易账户。
3. API Wallet 会使用这些资金进行交易。

## 管理 API Wallet

### 撤销访问权限

1. 打开 [Aster API Wallet](https://www.asterdex.com/en/api-wallet)。
2. 找到对应 API Wallet。
3. 点击 **撤销** 或 **删除**。

### 创建新的 API Wallet

可以为不同用途创建多个 API Wallet。建议先删除不再使用的旧钱包，或为不同应用分别创建独立钱包。

## 安全建议

- 不要泄露 API Wallet 私钥。
- 将凭证保存在安全的密码管理器中。
- 不使用时撤销权限。
- 为不同应用使用独立钱包。
- 定期检查 API Wallet 活动。

## 故障排查

| 问题 | 解决方法 |
| --- | --- |
| 认证失败 | 检查 User、Signer 和 Private Key 是否填写正确 |
| 签名无效 | 确认私钥已移除 `0x` 前缀 |
| 余额不足 | 向 Aster DEX 充值 |
| 找不到 API Wallet | 在 asterdex.com 创建新的 API Wallet |

## 支持的链

Aster DEX 支持多条 EVM 链，包括 Ethereum Mainnet、BNB Smart Chain（BSC）、Polygon 等。充值时可选择所需链。
