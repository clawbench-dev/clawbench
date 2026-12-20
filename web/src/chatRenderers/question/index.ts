// question family — the AskUserQuestion card body + its click handler wiring.
//
// The card's DOM state machine (selection, supplementary note, submit / revert,
// restore from the answer store) and the click handler live in ./state.ts; the
// handler is attached to this declaration as `onAction`. They find their
// targets in this markup by class name:
//
//   .ask-question-view[data-ask-key]  .ask-question-item[data-qi][data-multi]
//   [data-key] [data-custom-key]  .ask-question-option[data-label][data-value]
//   .ask-question-option.selected  .ask-supplementary-input[data-qi]
//   .ask-question-submit  .ask-question-recommend  .ask-submit-kbd
//   .ask-option-indicator--radio / --checkbox
//
// Those attribute names are part of the contract: renaming one makes a control
// silently stop responding. The rendered HTML is pinned byte for byte by
// utils/__tests__/renderGolden.test.ts.
//
// Moved verbatim out of utils/renderToolDetail.ts.

import type { RenderDecl, ToolBlockCtx, ToolSummaryBlock } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { gt } from '@/composables/useLocale'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'
import { localizedToolName } from '@/utils/toolNames.ts'
import { MessageSquarePlus } from 'lucide-vue-next'
import {
  mountHtmlInput,
  str,
  classifyAskQuestionsInput,
  askSubmitHint,
  noteDeliverableFor,
} from '@/utils/toolRenderKit.ts'
import { handleAskQuestionAction } from './state.ts'

/**
 * Render AskUserQuestion tool input as an interactive question card.
 * Shows question header, question text, and selectable option buttons.
 * Clicking an option is handled by the declaration's `onAction`
 * (./state.ts handleAskQuestionAction, registered by renderToolDetail).
 */
function renderAskUserQuestion(input: ToolInput, blockCtx?: ToolBlockCtx): string {
  const kind = classifyAskQuestionsInput(input)
  if (kind === 'malformed') {
    // Malformed-data notice — can never be answered.
    return `<div class="ask-question-view ask-invalid"><div class="ask-question-empty">${escapeHtml(gt('tool.askUser.invalidFormat'))}</div></div>`
  }
  if (kind === 'empty') {
    // Neutral empty placeholder — no input yet / no questions to show.
    return `<div class="ask-question-view"><div class="ask-question-empty">${escapeHtml(gt('tool.askUser.noQuestions'))}</div></div>`
  }
  const questions = input.questions as Array<Record<string, unknown>>

  // Identity for the answer-state store. A card without it is still fully
  // usable — it just cannot survive a re-render (the historical behaviour).
  const askKeyAttr = blockCtx?.askKey ? ` data-ask-key="${escapeHtml(blockCtx.askKey)}"` : ''

  // Live elicitation (ACP `elicitation/create`): the agent is BLOCKED until
  // this card is answered, so submitting must post the selection back instead
  // of sending a chat message (see submitElicitation). The id is the card's
  // handle on that pending request.
  const elicitationId = str(input.elicitationId)
  const elicitationAttr = elicitationId ? ` data-elicitation-id="${escapeHtml(elicitationId)}"` : ''
  // The pending request disappears in three ways: the user answered (success),
  // nobody answered within the 30-minute backstop (error), or the turn ended
  // first (interrupted). Only the answered one is a finished record; the other
  // two mean "未作答", and the card must stay clickable so a late answer can
  // still be submitted — as an ordinary chat message, since the RPC is gone
  // (see submitAskView).
  const elicitationDone = !!elicitationId && !!blockCtx?.done
  const answered = elicitationDone && blockCtx?.status === 'success'
  // Still blocking the agent: Submit must travel back as the RPC result.
  const live = !!elicitationId && !elicitationDone
  const liveAttr = live ? ' data-elicitation-live="1"' : ''
  const readOnly = answered
  const readOnlyAttr = readOnly ? ' data-readonly="1"' : ''

  // `tabindex="-1"` makes the card programmatically focusable (not tab-reachable,
  // so it does not add a stop to keyboard navigation). This is what lets the
  // Ctrl/Cmd+Enter shortcut work after a MOUSE selection: the options are
  // <div>s, so clicking one leaves focus on <body>, and a keydown fired there
  // never reaches the card container the shortcut is bound to. See focusAskView.
  let html = `<div class="ask-question-view"${askKeyAttr}${elicitationAttr}${liveAttr}${readOnlyAttr} tabindex="-1">`

  for (let qi = 0; qi < questions.length; qi++) {
    const q = questions[qi]
    const header = str(q.header)
    const question = str(q.question)
    const multiSelect = !!q.multiSelect
    const options = Array.isArray(q.options) ? q.options : []
    // `key` / `customKey` exist only on elicitation questions: the agent wants
    // answers keyed by JSON-schema property name, and the "type your own
    // answer" companion field has its own property.
    const fieldKey = str(q.key)
    const customKey = str(q.customKey)

    html += `<div class="ask-question-item" data-multi="${multiSelect}" data-qi="${qi}"`
    if (fieldKey) html += ` data-key="${escapeHtml(fieldKey)}"`
    if (customKey) html += ` data-custom-key="${escapeHtml(customKey)}"`
    html += '>'

    if (header) {
      html += `<div class="ask-question-header">${escapeHtml(header)}</div>`
    }
    if (question) {
      html += `<div class="ask-question-text">${escapeHtml(question)}</div>`
    }

    if (options.length > 0) {
      // Option labels are the VALUE the user is choosing, not references: a
      // chip inside one would swallow the click that selects the option (the
      // card handler routes every click in an option to selection).
      html += `<div class="ask-question-options" ${ANNOTATION_SKIP_ATTR}>`
      for (let oi = 0; oi < options.length; oi++) {
        const opt = options[oi]
        const label = typeof opt === 'string' ? opt : (opt.label || '')
        const desc = typeof opt === 'object' ? (opt.description || '') : ''
        // `value` is what the agent expects back (JSON-schema `const`); the
        // label is only what the user reads. They coincide for every backend
        // seen so far, but they are separate fields on the wire.
        const value = typeof opt === 'object' ? (str((opt as Record<string, unknown>).value) || label) : label
        html += `<div class="ask-question-option" data-qi="${qi}" data-oi="${oi}" data-label="${escapeHtml(label)}" data-value="${escapeHtml(value)}">`
        // The indicator is an EMPTY box drawn entirely in CSS (see
        // .ask-option-indicator in web/css/components.css) — never a glyph. A
        // glyph's size depends on the font, so no ◯/● (or ☐/☑) pair can be kept
        // size-matched across fonts; a fixed box is identical everywhere. State
        // is carried by the option's `.selected` class alone, so the markup for
        // the two states is byte-identical.
        const indicatorVariant = multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'
        html += `<span class="ask-option-indicator ${indicatorVariant}"></span>`
        html += '<div class="ask-option-content">'
        html += `<span class="ask-option-label">${escapeHtml(label)}</span>`
        if (desc) {
          html += `<span class="ask-option-desc">${escapeHtml(desc)}</span>`
        }
        html += '</div>'
        html += '</div>'
      }
      html += '</div>'
    }

    // Every question carries its own note box, directly under that question, so
    // a multi-question card never has to guess which question a note belongs to.
    // A live elicitation only offers it where the agent's form can accept it
    // (see noteDeliverableFor).
    if (!readOnly && noteDeliverableFor(q, live)) {
      html += '<div class="ask-question-supplementary">'
      html += `<label class="ask-supplementary-label">${escapeHtml(gt('tool.askUser.supplementary'))}</label>`
      // A textarea (not an input) so the note can run to several lines — a long
      // answer is unreadable in a single-line field. `rows="1"` + the auto-grow
      // in fitAskSupplementaryInput give the one-line look until the text wraps;
      // Enter inserts a newline (submission stays on the button), which is the
      // expectation a multiline box sets up. `data-qi` ties the box to its
      // question so the answer state and the submitted message can attribute it.
      html += `<textarea class="ask-supplementary-input" data-qi="${qi}" rows="1" placeholder="${escapeHtml(gt('tool.askUser.supplementaryPlaceholder'))}"></textarea>`
      html += '</div>'
    }

    html += '</div>'
  }

  // A read-only elicitation card (already answered) shows the questions as a
  // record: no note field and no buttons, since the pending request is gone.
  if (!readOnly) {
    html += '<div class="ask-question-actions">'
    // The chord hint sits in the empty space to the LEFT of the buttons (the row
    // is right-aligned, so `margin-right: auto` parks it against the far edge).
    // It is deliberately not inside the Submit button: it describes a keyboard
    // gesture for the whole card, not a second label on one button. Hidden on
    // touch-primary pointers by CSS (no physical keyboard there), which keeps
    // this a pure string renderer — no reactive platform read.
    html += `<kbd class="ask-submit-kbd">${escapeHtml(askSubmitHint())}</kbd>`
    // "Recommend" asks the AI for a suggestion by sending a chat message. That
    // is meaningless while the agent is blocked on this very request (the
    // message would queue behind the turn it is supposed to unblock), so a live
    // elicitation card offers only Submit. Once the request is gone (timed out /
    // turn ended) a chat message is exactly what Submit does anyway.
    if (!live) {
      html += `<button class="ask-question-recommend">${gt('tool.askUser.recommend')}</button>`
    }
    html += `<button class="ask-question-submit" disabled>${gt('tool.askUser.submit')}</button>`
    html += '</div>'
  }
  html += '</div>'

  return html
}

/** Card-strip summary: the first question's header, else its text. */
function askQuestionSummary(block: ToolSummaryBlock): string {
  const input = block.input
  if (!input || typeof input !== 'object' || Array.isArray(input)) return ''
  if (Array.isArray(input.questions) && input.questions.length > 0) {
    const q = input.questions[0] as Record<string, unknown>
    const header = (q.header || '') as string
    const question = (q.question || '') as string
    if (header) return header
    return question
  }
  return ''
}

const decls: RenderDecl[] = [
  {
    // The card sits inline in the message stream and opens as soon as it is
    // rendered, which is what makes it answerable without hunting for it.
    bindings: ['tool:AskUserQuestion'],
    presentation: 'inline',
    autoExpand: true,
    icon: MessageSquarePlus,
    category: 'ask',
    title: () => localizedToolName('AskUserQuestion'),
    summary: askQuestionSummary,
    mount: mountHtmlInput(renderAskUserQuestion),
    onAction: handleAskQuestionAction,
  },
]

export default decls
