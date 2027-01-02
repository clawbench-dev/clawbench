// 组件样例库入口（web/gallery.html）。
//
// 与主应用共用同一份全局样式与同一套组件：页面里展示的都是 web/src/components
// 下的真实组件，所以改组件后样例自动跟着变，不会出现「文档和代码对不上」。
//
// 样式清单与 web/index.html + App.vue 的引入保持一致；新增全局样式表时这里也
// 要补一行，否则样例里那个组件会退回浏览器默认外观。
import '../../css/variables.css'
import '../../css/base.css'
import '../../css/layout.css'
import '../../css/wide-screen.css'
import '../../css/markdown-common.css'
import '../../css/code-block.css'
import '../../css/code-block-header.css'
import '../../css/copy-button.css'
import '../../css/content.css'
import '../../css/table.css'
import '../../css/media-block.css'
import '../../css/components.css'
import '../../css/diff-rows.css'

import '../assets/self-hosted-fonts.css'
import '../assets/theme-picker.css'
import '../assets/hljs-light-override.css'
import '../assets/annotation-buttons.css'
import '../assets/code-viewer.css'
import '../assets/mono-icon-colors.css'
import '../assets/refresh-spin.css'
import '../assets/chat-actions.css'
import '../assets/tooltip.css'
import '../assets/dock.css'
import 'highlight.js/styles/github.css'
import 'highlight.js/styles/github-dark.css'

import { createApp } from 'vue'
import GalleryRoot from './GalleryRoot.vue'
import i18n from '@/i18n'
import { TipDirective } from '@/directives/tip'
import { LongPressDirective } from '@/directives/longPress'
import { installFooterBarScroll } from '@/utils/footerBarScroll'

const app = createApp(GalleryRoot)
app.use(i18n)
app.directive('tip', TipDirective)
app.directive('long-press', LongPressDirective)
// The gallery renders real ModalDialog / BottomSheet footers, so it needs the
// same footer scroll wiring as the app.
installFooterBarScroll()
app.mount('#app')
