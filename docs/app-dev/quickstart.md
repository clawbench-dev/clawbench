# 快速开始：十分钟做一个「只有页面」的应用

这个例子不写后端，只放两个文件：一个清单、一个网页。做完就能在左栏点开、问 AI 一句话。

## 1. 建目录

数据目录默认是 `~/.clawbench`（不确定就看「设置 → 配置手册」）。

```bash
mkdir -p ~/.clawbench/apps/hello
cd ~/.clawbench/apps/hello
```

目录名要和接下来清单里的 `id` 完全一样。

## 2. 写清单 `manifest.json`

```json
{
  "id": "hello",
  "name": "你好",
  "kind": "frontend",
  "description": "一个最小的示例：点一下，问 AI 一句话",
  "capabilities": ["ai.ask"]
}
```

`capabilities` 是能力白名单：没写的能力，页面调了也会被拒。

## 3. 写页面 `index.html`

```html
<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>你好</title>
</head>
<body>
  <button id="ask">问 AI 一句话</button>
  <pre id="out"></pre>

  <!-- 平台提供的客户端脚本，必须在调用之前加载 -->
  <script src="/clawbench-app-client.js"></script>
  <script>
    document.getElementById('ask').onclick = async () => {
      const out = document.getElementById('out')
      out.textContent = '思考中…'
      try {
        const result = await window.clawbench.invoke('ai.ask', {
          prompt: '用一句话介绍你自己',
        })
        out.textContent = result.text
      } catch (err) {
        out.textContent = '失败：' + err.message
      }
    }
  </script>
</body>
</html>
```

## 4. 装上

回到 ClawBench，去「设置 → 功能编排 → 应用中心」（点那一行的齿轮）：把这个目录压成 zip 传上去。

左栏会出现「你好」。点开，按按钮，等一句话出来。

## 为什么不能直接 fetch

页面和主界面在同一样页面里跑，技术上能自己 `fetch`——但别这么做：

- 平台改一个接口的字段名，经 SDK 调的应用不受影响，裸 `fetch` 会静默失效（没报错、就是没数据）；
- 清单的能力白名单判在能力入口上，绕过它就等于没有白名单。

`/clawbench-app-client.js` 提供 `window.clawbench`，所有平台调用都从这里走。这就是为什么上面那行 `<script>` 不能省。

## 下一步

- 想加图标：[应用清单](manifest.md#自定义图标)
- 想调更多能力：[应用清单](manifest.md#能力)
- 想写带后台的应用（能存文件、跑命令）：[后端（Go SDK）](backend-go.md)
- 想用 npm 包和打包器：[页面（前端 SDK）](frontend.md)
