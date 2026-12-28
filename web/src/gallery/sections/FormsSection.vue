<template>
  <div class="forms">
    <DemoCard
      title="表单控件两档密度"
      file="web/src/assets/form-controls.css"
      desc="全站唯一的表单控件样式表（全局，组件自己 import）。高度只有两档：默认「宽松」32dp（表单页、弹窗字段），加 --compact 是「紧凑」24dp（对齐 .fbtn / 开关 / .seg 的控件基准，用于设置行、工具条旁的字段）。同一个表单里并排的 input / select / 原生日期框必须同高。"
      code="<input class=&quot;form-input&quot; placeholder=&quot;宽松 32dp&quot; />
<input class=&quot;form-input form-input--compact&quot; placeholder=&quot;紧凑 24dp&quot; />
<select class=&quot;form-select&quot;><option>下拉框</option></select>
<textarea class=&quot;form-input form-textarea&quot; rows=&quot;2&quot;></textarea>"
    >
      <div class="form-grid">
        <label class="form-group">
          <span class="form-label">宽松（默认，32dp）</span>
          <input class="form-input" placeholder="项目名称" />
        </label>
        <label class="form-group">
          <span class="form-label">紧凑（--compact，24dp）</span>
          <input class="form-input form-input--compact" placeholder="紧凑字段" />
        </label>
        <label class="form-group">
          <span class="form-label">下拉框</span>
          <select class="form-select">
            <option>选项 A</option>
            <option>选项 B</option>
          </select>
        </label>
        <label class="form-group">
          <span class="form-label">等宽（font-mono）</span>
          <input class="form-input form-input--mono" value="0 9 * * 1-5" />
        </label>
        <label class="form-group">
          <span class="form-label">禁用</span>
          <input class="form-input" disabled value="不可编辑" />
        </label>
        <label class="form-group">
          <span class="form-label">文本域</span>
          <textarea class="form-input form-textarea" rows="2" placeholder="多行内容"></textarea>
        </label>
      </div>
    </DemoCard>

    <DemoCard
      title="标签 / 必填 / 提示 / 错误"
      file="web/src/assets/form-controls.css"
      desc=".form-group 是纵向的字段外壳（标签在上、控件在中、提示或错误在最下）。必填星号用 .required（主题色 --color-red）。提示 .form-hint 是说明字段是什么，错误 .form-error 是没通过校验——错误在的时候不显示提示，两条挤在一起读起来像两个人在说话。"
      code="<div class=&quot;form-group&quot;>
  <label class=&quot;form-label&quot; for=&quot;f-name&quot;>任务名 <span class=&quot;required&quot;>*</span></label>
  <input id=&quot;f-name&quot; class=&quot;form-input&quot; />
  <div class=&quot;form-hint&quot;>这个名字会出现在会话列表里</div>
  <div class=&quot;form-error&quot; role=&quot;alert&quot;>名字不能为空</div>
</div>"
    >
      <div class="form-grid">
        <div class="form-group">
          <label class="form-label" for="gallery-f-name">任务名 <span class="required">*</span></label>
          <input id="gallery-f-name" class="form-input" placeholder="每天汇总昨天的提交" />
          <div class="form-hint">这个名字会出现在会话列表里。</div>
        </div>
        <div class="form-group">
          <label class="form-label" for="gallery-f-err">执行间隔 <span class="required">*</span></label>
          <input id="gallery-f-err" class="form-input" aria-invalid="true" value="0" />
          <div class="form-error" role="alert">间隔必须是大于 0 的整数。</div>
        </div>
      </div>
    </DemoCard>

    <DemoCard
      title="FormField 表单字段外壳"
      file="web/src/components/common/FormField.vue"
      desc="字段外壳的组件版：标签、必填星号、提示 / 错误、以及 label 与控件的 id 关联都在这里（以前每个页面自己拼，for/id 大多没连上，点标签聚焦不到输入框）。控件仍由调用方写在插槽里，所以外观与直接写 .form-input 的旧代码完全一致，可以一处一处迁移。"
      code="<FormField label=&quot;任务名&quot; required hint=&quot;会出现在会话列表里&quot; v-slot=&quot;{ id, describedBy }&quot;>
  <input :id=&quot;id&quot; :aria-describedby=&quot;describedBy&quot; class=&quot;form-input&quot; />
</FormField>"
    >
      <div class="form-grid">
        <FormField v-slot="slot" label="任务名" required hint="会出现在会话列表里">
          <input :id="slot.id" :aria-describedby="slot.describedBy" class="form-input" placeholder="每天汇总昨天的提交" />
        </FormField>
        <FormField v-slot="slot" label="执行间隔" required error="间隔必须是大于 0 的整数">
          <input :id="slot.id" :aria-describedby="slot.describedBy" :aria-invalid="slot.invalid" class="form-input" value="0" />
        </FormField>
        <FormField v-slot="slot" label="字段名（紧凑档）" compact hint="用 --compact 时控件也加 form-input--compact">
          <input :id="slot.id" :aria-describedby="slot.describedBy" class="form-input form-input--compact" placeholder="紧凑" />
        </FormField>
      </div>
    </DemoCard>

    <DemoCard
      title="勾选行 .form-checkbox"
      file="web/src/assets/form-controls.css"
      desc="一行一个原生 16dp 方框 + accent-color（与设置页 .settings-item__choice 同一尺寸与配色）。真/假开关用 .settings-item__switch，三档以上用 .seg，多选清单用勾选行。"
      code="<label class=&quot;form-checkbox&quot;>
  <input type=&quot;checkbox&quot; v-model=&quot;onlyProject&quot; />
  <span>只在这个项目里可用</span>
</label>"
    >
      <label class="form-checkbox">
        <input type="checkbox" v-model="onlyProject" />
        <span>只在这个项目里可用</span>
      </label>
      <label class="form-checkbox">
        <input type="checkbox" v-model="autoRun" />
        <span>自动执行</span>
      </label>
      <label class="form-checkbox">
        <input type="checkbox" disabled />
        <span>禁用（不参与）</span>
      </label>
    </DemoCard>

    <DemoCard
      title="其它字段控件去哪找"
      file="docs/spec/client/design-guide.md"
      desc="表单里不是所有字段都是 input：下拉用 MenuSelect、筛选条用 FilterSelect、日期时间用 DateTimeField、真/假开关用 .settings-item__switch、二选一用 .seg、提交与取消用 .fbtn。各自在上面的基础控件段与弹层段有样例，不要另写一份。"
      code="<MenuSelect v-model=&quot;model&quot; :options=&quot;options&quot; block match-trigger-width />
<DateTimeField v-model=&quot;when&quot; type=&quot;datetime-local&quot; label=&quot;时间&quot; />
<label class=&quot;settings-item__switch&quot;>
  <input type=&quot;checkbox&quot; class=&quot;settings-item__switch-input&quot; />
  <span class=&quot;settings-item__switch-track&quot;></span>
</label>"
    >
      <div class="form-grid">
        <div class="form-group">
          <span class="form-label">MenuSelect（表单字段用 block）</span>
          <MenuSelect v-model="model" :options="options" block match-trigger-width />
        </div>
        <div class="form-group">
          <span class="form-label">DateTimeField</span>
          <DateTimeField v-model="when" type="datetime-local" label="时间" />
        </div>
        <div class="form-group">
          <span class="form-label">.settings-item__switch（真/假）</span>
          <label class="settings-item__switch">
            <input type="checkbox" class="settings-item__switch-input" v-model="switchOn" />
            <span class="settings-item__switch-track"></span>
          </label>
        </div>
        <div class="form-group">
          <span class="form-label">.seg（二选一）</span>
          <div class="seg" role="group" aria-label="分段控件示例">
            <button class="seg-btn" :class="{ active: seg === 'a' }" @click="seg = 'a'">跟随默认</button>
            <button class="seg-btn" :class="{ active: seg === 'b' }" @click="seg = 'b'">指定</button>
          </div>
        </div>
      </div>
      <div class="form-actions">
        <button class="fbtn">取消</button>
        <button class="fbtn fbtn-primary">保存</button>
      </div>
    </DemoCard>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import DemoCard from '../DemoCard.vue'
import '@/assets/form-controls.css'
import FormField from '@/components/common/FormField.vue'
import MenuSelect from '@/components/common/MenuSelect.vue'
import DateTimeField from '@/components/common/DateTimeField.vue'

const onlyProject = ref(true)
const autoRun = ref(false)
const switchOn = ref(true)
const seg = ref<'a' | 'b'>('a')
const model = ref<string | number | (string | number)[]>('a')
const when = ref('2026-12-27T09:30')
const options = [
  { value: 'a', label: '跟随专家默认' },
  { value: 'b', label: '指定模型' },
]
</script>

<style scoped>
.forms {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
}

.form-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(240 * var(--dp)), 1fr));
  gap: var(--space-6);
  align-items: start;
}

.forms :deep(.seg) {
  align-self: flex-start;
}

.form-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
  justify-content: flex-end;
}
</style>
