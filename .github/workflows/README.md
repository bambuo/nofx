# GitHub Actions 工作流

本目录包含 NOFX 项目的 GitHub Actions 工作流。

## 📚 文档索引

- [README.md](./README.md)：工作流总览与设计说明。
- `PERMISSIONS.md`：权限分析与安全模型。
- `TRIGGERS.md`：`pull_request`、`pull_request_target` 与 `workflow_run` 触发方式对比。
- `FORK_PR_FLOW.md`：Fork PR 提交流程分析。
- `FLOW_DIAGRAM.md`：流程图与快速参考。
- `SECRETS_SCANNING.md`：密钥扫描方案与 TruffleHog 配置。

## PR 检查工作流

项目采用**两个工作流配合**的方式，同时支持内部 PR 和 Fork PR 的安全检查。

### 1. `pr-checks-run.yml`：执行检查

- **触发时机：** PR 打开、同步更新或重新打开。
- **权限：** 只读。
- **用途：** 在只读权限下运行全部检查，因此可以安全处理 Fork PR。
- **执行内容：**
  - 检查 PR 标题是否符合 Conventional Commits。
  - 计算 PR 规模。
  - 运行后端检查：Go 格式、`go vet`、测试。
  - 运行前端检查：lint、类型检查、构建。
  - 将检查结果保存为制品。

该工作流只有读取权限，不能访问仓库密钥或修改仓库，因此适合在 Fork PR 上运行。

### 2. `pr-checks-comment.yml`：发布检查结果

- **触发时机：** `pr-checks-run.yml` 完成后，通过 `workflow_run` 触发。
- **权限：** 对 pull requests、issues 具有写入权限。
- **用途：** 在主仓库上下文中读取制品并将检查结果评论到 PR。
- **执行内容：**
  - 下载 `pr-checks-run.yml` 生成的制品。
  - 读取检查结果。
  - 向 PR 发布汇总评论。

该工作流拥有写权限，但不会执行 Fork 中的不可信代码，只读取预先保存的检查结果。

### 3. `pr-checks.yml`：严格检查

- **触发时机：** PR 更新。
- **权限：** 读取权限，并在适用场景下按条件写入。
- **用途：** 执行合并前必须通过的检查。
- **执行内容：**
  - 校验 PR 标题。
  - 根据改动规模和文件类型自动添加标签（仅限非 Fork PR）。
  - 运行 Go 后端测试。
  - 运行 React/TypeScript 前端测试。
  - 使用 Trivy、Gitleaks 进行安全扫描。

Fork PR 只运行测试和安全扫描等只读操作；非 Fork PR 可以添加标签和评论。

## 为什么 PR 检查拆成两个工作流

来自 Fork 的 PR 无法获得写入评论、添加标签或访问密钥所需的 `GITHUB_TOKEN` 权限。这可以防止恶意贡献者窃取仓库密钥、修改工作流或批量发布垃圾评论。

```text
提交 Fork PR
       ↓
pr-checks-run.yml
  - 只读权限运行全部检查
  - 将结果保存为制品
       ↓
pr-checks-comment.yml
  - 由 workflow_run 触发
  - 在主仓库上下文运行
  - 下载制品并发布评论
```

`workflow_run` 在主仓库上下文中运行，因此可以用主仓库的写权限给 Fork PR 评论；同时，评论工作流不会执行 Fork PR 的代码，只读取已经生成的检查数据。

## 工作流对比

| 工作流 | 支持 Fork PR | 写权限 | 阻止合并 | 用途 |
| --- | --- | --- | --- | --- |
| `pr-checks-run.yml` | ✅ | ❌ | ❌ | 建议性检查 |
| `pr-checks-comment.yml` | ✅ | ✅（仅主仓库上下文） | ❌ | 发布检查结果 |
| `pr-checks.yml` | ✅ | ⚠️ 部分 | ✅ | 强制检查 |

## 历史说明

旧的 `pr-checks-advisory.yml.old` 在 Fork PR 上存在权限问题，现已由 `pr-checks-run.yml` 与 `pr-checks-comment.yml` 的组合替代。

## 测试工作流

### Fork PR（派生仓库 PR）

1. Fork 仓库并在自己的分支中修改。
2. 向主仓库提交 PR。
3. 确认 `pr-checks-run.yml` 能以只读方式完成，`pr-checks-comment.yml` 能发布评论，`pr-checks.yml` 会运行测试并跳过需要写权限的标签操作。

### 主仓库分支 PR

1. 在主仓库创建分支并修改。
2. 提交 PR。
3. 确认所有工作流正常运行并自动添加标签和评论。

## 参考资料

- [GitHub Actions 安全实践（第一部分）](https://securitylab.github.com/research/github-actions-preventing-pwn-requests/)
- [安全地从不可信工作流发布评论](https://securitylab.github.com/research/github-actions-building-blocks/)
- [GitHub Actions workflow_run 触发器](https://docs.github.com/en/actions/using-workflows/events-that-trigger-workflows#workflow_run)
