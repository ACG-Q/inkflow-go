# 多页模板与相关页面重设计实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 按方案 A 为模板增加多页底图、按页控件与逐页签署输出，并用 oil-ui 重设计模板编辑器、签署页和签署记录页的多页体验。

**架构：** 后端新增 `template_pages` 表，控件通过 `page_id` 归属页面，规则保持模板级；签署接口按页接收文本图层并输出多张 PNG，记录表保存 `image_urls`；前端模板、签署、记录统一使用 `pages` 数据结构，保留旧单页接口兼容。

**技术栈：** Go + Gin + SQLite（modernc），Vue 3 + TypeScript + Fabric.js + Tailwind CSS，Vitest，oil-ui 截图与评审。

---

### 任务 1：后端数据模型与兼容迁移

**文件：**
- 修改：`internal/models/template.go`
- 修改：`internal/models/signing_record.go`
- 修改：`internal/database/db.go`
- 测试：`internal/handlers/handlers_test.go`（`setupDB` 增加新表与列）

- [x] 1. 在 `models/template.go` 增加 `TemplatePage`，`Control` 增加 `PageID`，`TemplateWithHandwriting` 增加 `Pages`；`models/signing_record.go` 增加 `ImageURLs []string`。
- [x] 2. 在 `database/db.go` 创建 `template_pages`，通过 `pragma_table_info` 守卫为 `template_controls` 加 `page_id`、为 `signing_records` 加 `image_urls`，并回填旧模板第 1 页和控件 `page_id`。
- [x] 3. 更新 `handlers_test.go` 的 `setupDB` 建表语句，加入 `template_pages`、`template_controls.page_id`、`signing_records.image_urls`。
- [x] 4. 运行 `go test ./...`，预期现有测试全部通过。

### 任务 2：模板页面 CRUD、上传、导出导入

**文件：**
- 修改：`internal/handlers/templates.go`
- 测试：`internal/handlers/handlers_test.go`

- [x] 1. 编写失败测试 `TestUpdateAndGetMultiPageTemplate`：PUT 两页和分属两页的控件，断言 GET 返回两页、控件 `page_id` 正确且 `templates` 旧字段等于第一页。
- [x] 2. 实现 `queryPages`、`ensureDefaultPage`，`GetTemplateHandler` 返回 `pages`；无页面时根据旧字段合成第 1 页。
- [x] 3. 扩展 `UpdateTemplateHandler` 请求体 `pages`：按数组顺序创建/更新/删除页面，绑定控件 `page_id`，同步旧 `bg_image/width/height`；未传 `pages` 时保留旧行为并绑定默认页。
- [x] 4. 重写 `UploadTemplateFileHandler`：PDF 全部页面写入 `template_pages`；图片写为单页；支持表单字段 `append=1` 追加页面；返回 `pages` 元数据。
- [x] 5. 扩展 `ExportTemplateHandler`：`export_version` 升为 `3.0`，`template.json` 包含 `pages`，ZIP 写入 `pages/page_N.ext`。
- [x] 6. 扩展 `ImportTemplateHandler`：优先读取 `pages` 与 `pages/` 文件，映射控件页归属；旧 v2 ZIP 仍按单页导入。
- [x] 7. 编写导出导入往返测试并运行 `go test ./internal/handlers -run 'Template|MultiPage|Import|Export'`，预期全部通过。

### 任务 3：多页签署与记录输出

**文件：**
- 修改：`internal/models/signing_record.go`
- 修改：`internal/handlers/sign.go`
- 修改：`internal/handlers/records.go`
- 测试：`internal/handlers/handlers_test.go`

- [x] 1. 编写失败测试 `TestSignMultiPageCreatesImagePerPage`：准备两页底图，提交 `page_text_layers`，断言响应与记录的 `image_urls` 长度为 2，两张输出文件存在。
- [x] 2. `SignRequest` 增加 `PageTextLayers`，`signFlightKey` 纳入页面图层；`performSign` 按页面渲染、合成、命名并保存 `image_urls`，`image_url` 保持第一页兼容。
- [x] 3. 兼容旧请求：无 `page_text_layers` 时使用旧 `text_layer_data` 与第 1 页输出。
- [x] 4. `records.go` 查询 `image_urls` 并解析为数组，旧记录回退为 `[image_url]`。
- [x] 5. 运行 `go test ./...`，预期全部通过。

### 任务 4：前端多页数据契约与签署页

**文件：**
- 修改：`frontend/src/types/index.ts`
- 修改：`frontend/src/api/index.ts`
- 修改：`frontend/tests/api.spec.ts`
- 修改：`frontend/src/views/SignFront.vue`
- 新增：`frontend/src/utils/templatePages.ts`
- 新增：`frontend/tests/templatePages.spec.ts`

- [x] 1. 先写失败测试：API 映射 `pages`、`page_id`、`image_urls`，工具函数归一化旧单页模板、按页过滤控件、选择当前页。
- [x] 2. 扩展类型与 API：`TemplatePage`、`Control.pageId`、`SigningRecord.imageUrls`、上传返回 `pages`、签署提交 `page_text_layers`。
- [x] 3. `SignFront.vue` 改为多页：页面缩略/页码导航、按页切换底图与预览、当前页控件高亮、全局校验定位到首个错误页、逐页生成文本图层并提交。
- [x] 4. 以 oil-ui 轻路径重设计签署页：左侧多页字段分组与进度，右侧暖纸画布与悬浮页码条，保留粘贴表单与手动粘贴弹窗。
- [x] 5. 运行 `npm test`、`npm run build`，预期通过。

### 任务 5：模板编辑器多页工作台与 UI 重设计

**文件：**
- 修改：`frontend/src/views/AdminEditor.vue`
- 修改：`frontend/src/engine/editorCanvas.ts`
- 修改：`frontend/src/views/AdminTemplates.vue`
- 修改：`frontend/src/styles/ink.css`

- [x] 1. 编辑器维护 `pages` 状态与 `activePageIndex`，切页前保存当前 Fabric 控件，切页后重建画布、加载该页底图并恢复控件。
- [x] 2. 上传 PDF/图片后加载全部页面；支持追加页面入口；保存时发送 `pages` 与带 `page_id` 的控件。
- [x] 3. 以 oil-ui 轻路径重设计编辑器：左侧页面管理区带缩略图、页码、当前页标识和追加/删除操作；画布区显示页面上下文；移动端页面栏可横向滑动。
- [x] 4. 模板卡片/列表展示页数。
- [x] 5. 运行 `npm test`、`npm run build`，预期通过。

### 任务 6：签署记录多页预览与下载

**文件：**
- 修改：`frontend/src/views/AdminRecords.vue`
- 修改：`frontend/src/styles/ink.css`
- 新增：`frontend/src/utils/recordDownloads.ts`
- 新增：`frontend/tests/recordDownloads.spec.ts`

- [x] 1. 先写失败测试：记录页数回退、单页下载文件名、多页 ZIP 打包逻辑（可用注入 fetch 的轻量测试）。
- [x] 2. 记录列表/缩略图显示页数；预览弹窗支持多页切换；多页下载使用 ZIP 打包多张 PNG，单页保持原下载行为。
- [x] 3. 以 oil-ui 轻路径调整记录页多页标识与预览弹窗布局，保持现有暖纸墨绿视觉。
- [x] 4. 运行 `npm test`、`npm run build`，预期通过。

### 任务 7：真机验证与 oil-ui 截图评审

**文件：**
- 过程输出：`.oil-ui/multipage-workbench/`

- [x] 1. 启动后端与前端，准备含两页底图与控件的测试模板。
- [x] 2. 使用 oil-ui 截图脚本截取编辑器、签署页、记录页桌面与移动视口，检查控制台、溢出、对比度与弹窗可达性。
- [x] 3. 按 `references/visual-review.md` 派发独立视觉评审，按 `references/ux-review.md` 走查主要路径，修复高优先级问题。（独立评审与 UX 走查已完成，报告见 `.oil-ui/multipage-workbench/visual-review-report.md`、`.oil-ui/multipage-workbench/ux-review-report.md`；修复与复验记录见 `.oil-ui/multipage-workbench/REVIEW.md`）
- [x] 4. 最终验证保存、刷新、读回、签署下载、记录预览，并汇总未完成项与证据路径。
