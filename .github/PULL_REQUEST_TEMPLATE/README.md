# PR 模板

## 📋 模板概览

项目为不同类型的 PR 提供 4 个专用模板，便于贡献者快速补充必要信息。

### 1. 🔧 后端模板

文件：`backend.md`

适用于 Go 代码、API 接口、交易逻辑、后端性能优化和数据库修改。模板包含 Go 测试环境、安全考虑、性能影响、`go fmt` 与 `go build` 检查。

### 2. 🎨 前端模板

文件：`frontend.md`

适用于 UI/UX、React 组件、样式、浏览器兼容性和前端性能修改。模板包含截图或演示、浏览器测试、国际化、响应式设计和 `npm run lint`、`npm run build` 检查。

### 3. 📝 文档模板

文件：`docs.md`

适用于 README、API 文档、教程、代码注释和翻译。模板包含文档类型、内容质量、语言一致性和链接有效性检查。

### 4. 📦 通用模板

文件：`general.md`

适用于跨领域改动、混合类型 PR、构建配置、依赖更新，以及无法确定专用模板的场景。

## 🤖 自动模板建议

GitHub Action 会分析 PR 改动文件并给出模板建议：

1. 统计 PR 中各类文件的比例。
2. `.go` 文件超过 50% 时建议后端模板。
3. `.js/.ts/.tsx/.vue` 文件超过 50% 时建议前端模板。
4. `.md` 文件超过 70% 时建议文档模板。
5. 通过评论给出建议，并自动添加 `backend`、`frontend` 或 `documentation` 标签。

## 📖 使用方法

### 方法一：URL 参数（推荐）

创建 PR 时在 URL 中增加模板参数：

```text
https://github.com/YOUR_ORG/nofx/compare/dev...YOUR_BRANCH?template=backend.md
```

也可替换为 `frontend.md`、`docs.md` 或 `general.md`。

### 方法二：手动选择

创建 PR 后，根据页面顶部提示选择对应模板，并将内容复制到 PR 描述中。

### 方法三：按照自动建议修改

先使用任意模板创建 PR，再根据 GitHub Action 的评论建议更新描述。

## 🎯 最佳实践

- 创建 PR 前确定主要改动类型。
- 完整填写必填项。
- 描述清晰简洁。
- UI 改动附上截图。
- 提供测试通过证据。

## 🔧 自定义

- 模板文件位于 `.github/PULL_REQUEST_TEMPLATE/*.md`。
- 自动检测阈值配置在 `.github/workflows/pr-template-suggester.yml`。
- 新增模板时需要同步更新检测规则。

## ❓ 常见问题

**同时修改前后端时用哪个模板？** 使用通用模板，或选择主要改动对应的模板。

**自动建议不合适怎么办？** 可以忽略建议，继续使用当前模板。

**可以不使用模板吗？** 不推荐，模板可以确保审查所需信息完整。

**如何关闭自动建议？** 删除或停用 `.github/workflows/pr-template-suggester.yml`。
