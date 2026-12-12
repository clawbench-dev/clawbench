/* 应用的主逻辑。
 *
 * 规矩（AGENTS.md 里有完整说明，这里只列最容易踩的）：
 *
 *   - 调平台能力：clawbench.invoke(能力名, 参数)
 *   - 调自己的后端：clawbench.request(方法, 路径, 请求体)
 *   - 调外部服务：clawbench.outbound(服务名, 参数)
 *
 *   不要直接 fetch('/api/...')。那绕过了平台的校验，平台改一个字段，
 *   你的应用就会静默失效（页面不报错，就是没数据）。
 */

const $ask = document.getElementById('ask')
const $out = document.getElementById('out')

$ask.addEventListener('click', async () => {
  $out.textContent = '思考中…'
  try {
    const result = await window.clawbench.invoke('ai.ask', {
      prompt: '用一句话介绍你自己',
    })
    $out.textContent = result.text
  } catch (err) {
    $out.textContent = '失败：' + err.message
  }
})

/* 宿主环境：主题、语言、界面缩放。
 *
 * getContext() 是同步的，但脚本可能晚于平台注入，所以注册 onContext 更可靠。
 */
window.clawbench.onContext((ctx) => {
  // 只改应用自己的根容器。改 document.documentElement 等于改主界面的主题。
  const root = document.querySelector('.app')
  if (!root) return
  root.dataset.theme = ctx.themeBase
  root.lang = ctx.locale
})
