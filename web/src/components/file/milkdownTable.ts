/**
 * Table and selection controls for the visual markdown editor.
 *
 * Milkdown's gfm preset ships the table *schema* and a handful of commands, but
 * no UI: with the bare editor a table can only be typed, and a row/column that
 * is no longer wanted can only be emptied cell by cell. The preset's command
 * surface is also incomplete for what a GFM table allows — there is no delete
 * row/column/table command at all, and `addRowBefore` inserts a body row above
 * the header row, which the schema (`table_header_row table_row+`) rejects.
 *
 * This module reads the caret's table context and performs the edits directly
 * through ProseMirror transactions, keeping every rule of the schema intact:
 *
 *   - the header row is never removed (GFM has no table without one);
 *   - at least one body row stays, so "delete row" on the last row is disabled
 *     instead of producing a document the schema rejects;
 *   - "insert row above" in the header row inserts below it, which is where the
 *     user sees a new row appear anyway;
 *   - alignment is applied to the whole column, because the markdown serializer
 *     writes the alignment of the header cell only.
 */
import { Plugin, PluginKey } from '@milkdown/kit/prose/state'
import type { EditorState } from '@milkdown/kit/prose/state'
import type { EditorView } from '@milkdown/kit/prose/view'
import type { Node as PMNode } from '@milkdown/kit/prose/model'
import {
    addColumnAfter,
    addColumnBefore,
    deleteColumn,
    deleteRow,
    deleteTable,
    isInTable,
    selectedRect,
    tableNodeTypes,
} from '@milkdown/kit/prose/tables'
import type { TableRect } from '@milkdown/kit/prose/tables'

export type TableAlignment = 'left' | 'center' | 'right'

export interface TableContext {
    /** Position of the table node itself (what `view.nodeDOM` needs). */
    tablePos: number
    rowCount: number
    colCount: number
    /** Row/column of the caret, 0-based; the header row is row 0. */
    rowIndex: number
    colIndex: number
    alignment: TableAlignment
    canDeleteRow: boolean
    canDeleteCol: boolean
}

export type TableAction =
    | 'row-above'
    | 'row-below'
    | 'row-delete'
    | 'col-left'
    | 'col-right'
    | 'col-delete'
    | 'align-left'
    | 'align-center'
    | 'align-right'
    | 'table-delete'

type TableRole = 'table' | 'row' | 'cell' | 'header_row' | 'header_cell'

function tableRole(node: PMNode): TableRole | undefined {
    return (node.type.spec as { tableRole?: TableRole }).tableRole
}

function readAlignment(state: EditorState, tableDepth: number): TableAlignment {
    const { $from } = state.selection
    for (let depth = $from.depth; depth > tableDepth; depth--) {
        const role = tableRole($from.node(depth))
        if (role !== 'cell' && role !== 'header_cell') continue
        const value = $from.node(depth).attrs.alignment
        if (value === 'center' || value === 'right') return value
        return 'left'
    }
    return 'left'
}

/** Everything the floating table bar needs, or null when the caret is outside a table. */
export function readTableContext(state: EditorState): TableContext | null {
    if (!isInTable(state)) return null
    const rect = selectedRect(state)
    const { $from } = state.selection

    let tableDepth = -1
    for (let depth = $from.depth; depth > 0; depth--) {
        if (tableRole($from.node(depth)) === 'table') {
            tableDepth = depth
            break
        }
    }
    if (tableDepth < 0) return null

    const removedRows = rect.bottom - rect.top
    const removedCols = rect.right - rect.left
    return {
        tablePos: $from.before(tableDepth),
        rowCount: rect.map.height,
        colCount: rect.map.width,
        rowIndex: rect.top,
        colIndex: rect.left,
        alignment: readAlignment(state, tableDepth),
        // The header row must stay, and so must one body row.
        canDeleteRow: rect.top >= 1 && rect.map.height - 1 - removedRows >= 1,
        canDeleteCol: rect.map.width > 1 && !(rect.left === 0 && removedCols === rect.map.width),
    }
}

/**
 * Insert a body row at `index`, clamped so it never lands above the header row.
 * New cells copy the header's alignment so the column keeps its formatting.
 */
function insertRow(rect: TableRect, index: number): { pos: number; node: PMNode } | null {
    const { table, tableStart, map } = rect
    const types = tableNodeTypes(table.type.schema)
    const rowIndex = Math.max(1, Math.min(index, map.height))

    let pos = tableStart
    for (let i = 0; i < rowIndex; i++) pos += table.child(i).nodeSize

    const headerRow = table.child(0)
    const cells: PMNode[] = []
    for (let col = 0; col < map.width; col++) {
        const alignment = headerRow.child(col)?.attrs.alignment ?? 'left'
        const cell = types.cell.createAndFill({ alignment })
        if (cell) cells.push(cell)
    }
    if (cells.length === 0) return null
    return { pos, node: types.row.create(null, cells) }
}

/** Align the caret's whole column; GFM only serializes the header cell's value. */
function setColumnAlignment(state: EditorState, alignment: TableAlignment) {
    const rect = selectedRect(state)
    const tr = state.tr
    for (let row = 0; row < rect.map.height; row++) {
        for (let col = rect.left; col < rect.right; col++) {
            const pos = rect.tableStart + rect.map.map[col + row * rect.map.width]
            const cell = tr.doc.nodeAt(pos)
            if (!cell || cell.attrs.alignment === alignment) continue
            tr.setNodeMarkup(pos, undefined, { ...cell.attrs, alignment })
        }
    }
    return tr.docChanged ? tr : null
}

/**
 * Run one table action against the live view. Returns false when the action is
 * not applicable (no table, or the edit would break the schema) so callers can
 * keep the button in its disabled state.
 */
export function runTableAction(view: EditorView, action: TableAction): boolean {
    const state = view.state
    if (!isInTable(state)) return false
    const rect = selectedRect(state)
    const dispatch = view.dispatch.bind(view)

    const done = (ok: boolean) => {
        if (ok) view.focus()
        return ok
    }

    if (action.startsWith('align-')) {
        const tr = setColumnAlignment(state, action.slice('align-'.length) as TableAlignment)
        if (!tr) return true
        view.dispatch(tr)
        return done(true)
    }

    switch (action) {
        case 'table-delete':
            return done(deleteTable(state, dispatch))
        case 'row-delete': {
            const ctx = readTableContext(state)
            if (!ctx?.canDeleteRow) return false
            return done(deleteRow(state, dispatch))
        }
        case 'col-delete': {
            const ctx = readTableContext(state)
            if (!ctx?.canDeleteCol) return false
            return done(deleteColumn(state, dispatch))
        }
        case 'col-left':
            return done(addColumnBefore(state, dispatch))
        case 'col-right':
            return done(addColumnAfter(state, dispatch))
        default: {
            const index = action === 'row-above' ? rect.top : rect.bottom
            const row = insertRow(rect, index)
            if (!row) return false
            view.dispatch(state.tr.insert(row.pos, row.node))
            return done(true)
        }
    }
}

/**
 * Reports the caret's table context whenever it changes. The bar is positioned
 * from the table's DOM node, so only the context (not a rect) is reported.
 */
export function createTableContextPlugin(onChange: (ctx: TableContext | null) => void) {
    return new Plugin({
        key: new PluginKey('md-editor-table-context'),
        view: (view) => {
            let last = ''
            const report = (state: EditorState) => {
                const ctx = readTableContext(state)
                const signature = ctx ? JSON.stringify(ctx) : ''
                if (signature === last) return
                last = signature
                onChange(ctx)
            }
            report(view.state)
            return {
                update: (next, prev) => {
                    // Same doc object = no edit; only a moved selection matters then.
                    if (next.state.doc === prev.doc && next.state.selection.eq(prev.selection)) return
                    report(next.state)
                },
                destroy: () => onChange(null),
            }
        },
    })
}

export interface SelectionContext {
    from: number
    to: number
    empty: boolean
    /** In a table or code block: no inline marks, no block insertion. */
    blocked: boolean
    /** A block (a table) can be inserted at the caret. */
    canInsertBlock: boolean
}

export function readSelection(state: EditorState): SelectionContext {
    const { selection } = state
    const { $from } = selection
    let blocked = false
    for (let depth = $from.depth; depth > 0; depth--) {
        const node = $from.node(depth)
        if (tableRole(node) === 'table' || node.type.name === 'code_block') {
            blocked = true
            break
        }
    }
    return {
        from: selection.from,
        to: selection.to,
        empty: selection.empty,
        blocked,
        // Inserting a block anywhere else (a heading, a table cell) makes
        // ProseMirror split the enclosing block, so the button is only live in
        // a plain paragraph.
        canInsertBlock: !blocked && $from.parent.type.name === 'paragraph',
    }
}

/** Reports the caret/selection state the editor chrome depends on. */
export function createSelectionPlugin(onChange: (ctx: SelectionContext) => void) {
    return new Plugin({
        key: new PluginKey('md-editor-text-selection'),
        view: (view) => {
            let last = ''
            const report = (state: EditorState) => {
                const ctx = readSelection(state)
                const signature = `${ctx.from}:${ctx.to}:${ctx.canInsertBlock}`
                if (signature === last) return
                last = signature
                onChange(ctx)
            }
            report(view.state)
            return {
                update: (next, prev) => {
                    if (next.state.selection.eq(prev.selection)) return
                    report(next.state)
                },
            }
        },
    })
}
