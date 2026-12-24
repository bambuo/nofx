# 📦 文档迁移指南

## 变更内容

NOFX 文档已整理到结构化的 `docs/` 目录中，便于分类维护和导航。

## 文件位置（旧路径 → 新路径）

### 部署指南

- `DOCKER_DEPLOY.en.md` → `docs/getting-started/` 下的部署文档。
- `DOCKER_DEPLOY.md` → `docs/getting-started/` 下的中文部署文档。
- `CUSTOM_API.md` → `docs/getting-started/custom-api.md`。

### 社区文档

- `HOW_TO_POST_BOUNTY.md` → `docs/community/bounty-guide.md`。
- `INTEGRATION_BOUNTY_HYPERLIQUID.md` → `docs/community/bounty-hyperliquid.md`。
- `INTEGRATION_BOUNTY_ASTER.md` → `docs/community/bounty-aster.md`。

### 国际化文档

- `README.zh-CN.md` → `docs/i18n/zh-CN/README.md`。
- `README.ru.md` → `docs/i18n/ru/README.md`。
- `README.uk.md` → `docs/i18n/uk/README.md`。
- `常见问题.md` → `docs/guides/faq.zh-CN.md`。

## 根目录保留文件

以下文件保留在根目录，供 GitHub 自动识别：

- `README.md`
- `LICENSE`
- `CONTRIBUTING.md`
- `CODE_OF_CONDUCT.md`
- `SECURITY.md`

## 迁移原因

此前根目录堆积了 15 个以上 Markdown 文件，语言混杂且难以查找。整理后：

```text
nofx/
├── README.md              # 项目主页
├── LICENSE                # 开源许可证
├── CONTRIBUTING.md        # 贡献指南
├── CODE_OF_CONDUCT.md     # 行为准则
├── SECURITY.md            # 安全政策
└── docs/
    ├── README.md          # 文档中心
    ├── getting-started/   # 安装与配置
    ├── guides/            # 使用指南
    ├── community/         # 社区与贡献
    ├── architecture/      # 架构与开发
    └── i18n/              # 历史多语言入口（内容统一为中文）
```

新结构使根目录更整洁，文档分类明确，也便于后续扩展。

## 文档目录说明

- **`getting-started/`**：部署与配置，包括模型 API、各交易所 API 钱包与密钥配置。
- **`guides/`**：常见问题、故障排查、Prompt 与指标说明。
- **`community/`**：贡献流程、悬赏任务、迁移公告和官方账号。
- **`architecture/`**：系统设计、策略模块、Agent、交易领域模型。
- **`i18n/`**：保留旧多语言入口路径，并统一提供中文内容。

## 更新已有链接

如果书签或文档引用了旧路径，请替换为对应新路径。例如：

```markdown
<!-- 旧链接 -->
[自定义 API](CUSTOM_API.md)

<!-- 新链接 -->
[自定义 API](docs/getting-started/custom-api.md)
```

GitHub 对部分旧文件链接可能保留重定向，但建议尽快更新。

## 贡献者指南

开始阅读文档时，请先进入 [docs/README.md](README.md)。新增文档应放入对应分类目录，并同步更新该目录的索引和文档中心。

常用搜索命令：

```bash
find docs -name "*.md"
grep -r "关键词" docs/
```

## 本次整理使用的提交类型

整理工作采用 `docs:` 类型提交，并在提交说明中列出文档移动、导航更新和模板新增等内容。

## 需要帮助

- 文档入口：[docs/README.md](README.md)
- 问题反馈：[GitHub Issues](https://github.com/NoFxAiOS/nofx/issues)
- 社区交流：[Telegram](https://t.me/nofx_dev_community)
- 贡献文档：参见[贡献指南](../CONTRIBUTING.md)

---

**迁移日期：** 2025-11-01
**维护者：** Tinkle Community

[← 返回文档首页](README.md)
