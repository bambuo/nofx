# 📢 现有 PR 评论模板

维护者可使用以下模板向现有 PR 介绍新的管理系统。

## 标准模板

```markdown
嗨 @{username}！👋

感谢您为 NOFX 做出的贡献！

## 🚀 新的 PR 管理系统

我们正在引入新的 PR 管理系统，以提高代码质量并加快审查速度。您的 PR **不会被阻止**，我们会继续按当前标准审查和合并。

### ✨ 可选：按新标准自检

我们在本地提供只读的健康检查脚本：

```bash
cd /path/to/your/nofx-fork
git checkout <your-branch-name>
./scripts/pr-check.sh
```

脚本会分析改动、列出已有优点和潜在问题，并给出具体修复建议；它不会修改文件。修复后再次运行检查，确认无误后正常推送即可。

### 📖 了解更多

- [迁移公告](https://github.com/NoFxAiOS/nofx/blob/dev/docs/community/MIGRATION_ANNOUNCEMENT.md)
- [贡献指南](https://github.com/NoFxAiOS/nofx/blob/dev/CONTRIBUTING.md)

### ❓ 问题？

欢迎在这里直接提问。🙏

---

**注意：** 对现有 PR 而言，这项迁移完全可选。
```

## 简短版

```text
👋 嗨！感谢提交 PR！

我们正在引入新的 PR 管理系统，但不会阻止或延迟当前 PR 的正常审查。
如果想提前自检，可在本地分支运行 `./scripts/pr-check.sh`。
```

## 批量评论脚本

```bash
#!/bin/bash

# 为所有开放 PR 发布说明
gh pr list --state open --json number --jq '.[].number' | while read pr_number; do
  echo "正在评论 PR #$pr_number"
  gh pr comment "$pr_number" --body "👋 嗨！感谢提交 PR！新的 PR 管理系统为可选自检，不会阻止当前 PR 的正常审查。"
  echo "✅ 已评论 PR #$pr_number"
  sleep 2
done
```
