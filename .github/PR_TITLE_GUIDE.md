# PR 标题指南

## 📋 概述

我们建议使用 **Conventional Commits** 格式保持 PR 标题一致。该格式属于建议，并非强制要求，不会阻止 PR 合并。

## ✅ 推荐格式

```text
type(scope): description
```

示例：

```text
feat(trader): add new trading strategy
fix(api): resolve authentication issue
docs: update README
chore(deps): update dependencies
ci(workflow): improve GitHub Actions
```

## 📖 详细说明

### 类型（必填）

| 类型 | 含义 | 示例 |
| --- | --- | --- |
| `feat` | 新功能 | `feat(trader): add stop-loss feature` |
| `fix` | 缺陷修复 | `fix(api): handle null response` |
| `docs` | 文档修改 | `docs: update installation guide` |
| `style` | 不改变功能的格式调整 | `style: format code with prettier` |
| `refactor` | 重构 | `refactor(exchange): simplify connection logic` |
| `perf` | 性能优化 | `perf(ai): optimize prompt processing` |
| `test` | 新增或修改测试 | `test(trader): add unit tests` |
| `chore` | 构建流程或辅助工具变更 | `chore: update dependencies` |
| `ci` | CI/CD 变更 | `ci: add test coverage report` |
| `security` | 安全修复 | `security: update vulnerable dependencies` |
| `build` | 构建系统或外部依赖变更 | `build: upgrade webpack to v5` |

### 范围（可选）

| 范围 | 含义 |
| --- | --- |
| `exchange` | 交易所相关 |
| `trader` | 交易员或交易策略 |
| `ai` | AI 模型相关 |
| `api` | API 接口 |
| `ui` | 用户界面 |
| `frontend` | 前端代码 |
| `backend` | 后端代码 |
| `security` | 安全相关 |
| `deps` | 依赖 |
| `workflow` | GitHub Actions 工作流 |
| `github` | GitHub 配置 |
| `actions` | GitHub Actions |
| `config` | 配置文件 |
| `docker` | Docker 相关 |
| `build` | 构建相关 |
| `release` | 发布相关 |

改动涉及多个范围时可以省略范围，或选择最主要的范围。

### 描述（必填）

- 使用一般现在时，例如 `add` 而不是 `added`。
- 以小写字母开头。
- 末尾不加句号。
- 简洁说明改了什么。

## 🎯 完整示例

推荐标题：

```text
feat(trader): add risk management system
fix(exchange): resolve connection timeout issue
docs: add API documentation for trading endpoints
style: apply consistent code formatting
refactor(ai): simplify prompt processing logic
perf(backend): optimize database queries
test(api): add integration tests for auth
chore(deps): update TypeScript to 5.0
ci(workflow): add automated security scanning
security(api): fix SQL injection vulnerability
build(docker): optimize Docker image size
```

需要改进的标题：

| 不推荐的标题 | 问题 | 改进示例 |
| --- | --- | --- |
| `update code` | 过于模糊 | `refactor(trader): simplify order execution logic` |
| `Fixed bug` | 首字母大写且不具体 | `fix(api): handle edge case in login` |
| `Add new feature.` | 有多余句号且不具体 | `feat(ui): add dark mode toggle` |
| `changes` | 不符合格式 | `chore: update dependencies` |
| `feat: Added new trading algo` | 时态错误 | `feat(trader): add new trading algorithm` |

## 🤖 自动检查行为

当标题不符合格式时：

1. **不会阻止合并**：检查项标记为建议性质。
2. **给出友好提醒**：机器人会在 PR 中评论格式说明和示例。
3. **可随时更新**：修改标题后会自动重新检查，无需关闭并重新打开 PR。

## 🔧 配置说明

支持的类型和范围配置在 `.github/workflows/pr-checks.yml`。新增范围时需要同步更新：

1. `.github/workflows/pr-checks.yml` 中的 `scopes`。
2. `.github/workflows/pr-checks-run.yml` 中的正则（可选）。
3. 本指南。

## 📚 为什么使用 Conventional Commits

- 自动生成分类清晰的更新日志。
- 配合语义化版本：`feat` 对应 MINOR，`fix` 对应 PATCH，`BREAKING CHANGE` 对应 MAJOR。
- 让 PR 目的和 Git 历史更易读。
- 统一团队提交风格。

## ❓ 常见问题

**必须遵守吗？** 不是，只是推荐格式。

**忘记格式怎么办？** 根据机器人评论修改标题即可。

**一个 PR 可以包含多种改动吗？** 可以，建议选择主要类型，或拆分为多个更易审查的 PR。

**可以省略范围吗？** 可以，范围是可选项。

**如何标记破坏性变更？** 在类型后添加 `!`，或在描述中写入 `BREAKING CHANGE:`。

## 📊 提交类型统计

```bash
git log --oneline --no-merges | \
  grep -oE '^[a-f0-9]+ (feat|fix|docs|style|refactor|perf|test|chore|ci|security|build)' | \
  cut -d' ' -f2 | sort | uniq -c | sort -rn
```

## ✅ 提交前检查

- [ ] 包含有效类型。
- [ ] 以小写字母开头。
- [ ] 使用一般现在时。
- [ ] 表达简洁，最好少于 50 个字符。
- [ ] 准确描述改动内容。
