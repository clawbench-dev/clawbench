# 应用脚手架

复制一份，改成你自己的。

```bash
cp -r hosted-apps-dev/scaffold ~/.clawbench/apps/my-app
```

`manifest.json` 里的 `id` 已经写成 `my-app`，和上面的目录名对得上，所以复制完就能用。
改成别的名字时记住一条：**`id` 必须和目录名完全一样**（只能小写字母、数字、连字符）。
`name` 是左栏里显示的名字，随便填。

改完在「设置 → 功能编排 → 应用中心」里点刷新就能看到它。

## 里面有什么

| 文件 | 说明 |
|---|---|
| [`../AGENTS.md`](../AGENTS.md) | **规约**。写应用之前先读，也用 AI 写应用时一并交给它 |
| `manifest.json` | 清单：id、名称、能力声明 |
| `index.html` | 页面入口，引了平台的客户端脚本 |
| `app.js` | 逻辑，演示了调平台能力 + 接收宿主环境 |
| `style.css` | 样式，带"别外泄"的注释和配色变量 |
| `icon.svg` | 左栏显示的小图标 |

## 这个脚手架不做的事

- **不带后端**。要后端才加：清单里写 `command`，目录里放你自己的服务。
  **页面代码不用改。**
- **不用构建工具**。没有 npm、没有打包，直接是浏览器能跑的静态文件。
  想用 Vue/React 自己加构建，只要产物是静态文件就能放进来。

## 下一步

- 完整文档：[`docs/app-dev/`](../../docs/app-dev/README.md)
- 平台规格：[`docs/spec/features/hosted-apps.md`](../../docs/spec/features/hosted-apps.md)
- 完整例子：[`todo-app`](../todo-app/)，先看上一级那份 [`README`](../README.md)
