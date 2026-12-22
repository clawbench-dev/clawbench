import { describe, expect, it, vi, afterEach } from 'vitest'
import { installBranchChipClick, openBranchInHistory } from '@/utils/branchChipClick'
import { consumePendingBranchNav, pendingBranch, _resetPendingBranchForTesting } from '@/composables/useBranchNavigation'

function makeChip(branch: string): HTMLElement {
    const chip = document.createElement('span')
    chip.className = 'chat-branch-name'
    chip.setAttribute('data-branch-name', branch)
    chip.textContent = branch
    document.body.appendChild(chip)
    return chip
}

afterEach(() => {
    document.body.innerHTML = ''
    _resetPendingBranchForTesting()
})

describe('installBranchChipClick', () => {
    it('calls back with the branch name of the clicked chip', () => {
        const open = vi.fn()
        const stop = installBranchChipClick(open)
        const chip = makeChip('feature/login')
        chip.dispatchEvent(new MouseEvent('click', { bubbles: true, button: 0 }))
        expect(open).toHaveBeenCalledWith('feature/login')
        stop()
    })

    it('opens the branch when the trailing icon button is clicked', () => {
        const open = vi.fn()
        const stop = installBranchChipClick(open)
        const chip = makeChip('feature/login')
        const btn = document.createElement('button')
        btn.className = 'chat-branch-open-btn'
        btn.setAttribute('data-branch-name', 'feature/login')
        chip.after(btn)
        btn.dispatchEvent(new MouseEvent('click', { bubbles: true, button: 0 }))
        expect(open).toHaveBeenCalledWith('feature/login')
        stop()
    })

    it('works when the click lands on an element nested inside the chip', () => {
        const open = vi.fn()
        const stop = installBranchChipClick(open)
        const chip = makeChip('main')
        const inner = document.createElement('span')
        chip.appendChild(inner)
        inner.dispatchEvent(new MouseEvent('click', { bubbles: true, button: 0 }))
        expect(open).toHaveBeenCalledWith('main')
        stop()
    })

    it('ignores modified clicks', () => {
        const open = vi.fn()
        const stop = installBranchChipClick(open)
        const chip = makeChip('main')
        chip.dispatchEvent(new MouseEvent('click', { bubbles: true, button: 0, ctrlKey: true }))
        expect(open).not.toHaveBeenCalled()
        stop()
    })

    it('ignores a click the drag guard already cancelled', () => {
        const open = vi.fn()
        const stop = installBranchChipClick(open)
        const chip = makeChip('main')
        const ev = new MouseEvent('click', { bubbles: true, button: 0, cancelable: true })
        ev.preventDefault()
        chip.dispatchEvent(ev)
        expect(open).not.toHaveBeenCalled()
        stop()
    })

    it('ignores a plain span that is not a branch chip', () => {
        const open = vi.fn()
        const stop = installBranchChipClick(open)
        const span = document.createElement('span')
        span.textContent = 'main'
        document.body.appendChild(span)
        span.dispatchEvent(new MouseEvent('click', { bubbles: true, button: 0 }))
        expect(open).not.toHaveBeenCalled()
        stop()
    })

    it('stops the click from reaching a host handler underneath', () => {
        const open = vi.fn()
        const stop = installBranchChipClick(open)
        const host = vi.fn()
        const wrapper = document.createElement('div')
        wrapper.addEventListener('click', host)
        const chip = makeChip('main')
        wrapper.appendChild(chip)
        document.body.appendChild(wrapper)
        chip.dispatchEvent(new MouseEvent('click', { bubbles: true, button: 0 }))
        expect(host).not.toHaveBeenCalled()
        stop()
    })
})

describe('openBranchInHistory', () => {
    it('stores the request before switching tabs', () => {
        const order: string[] = []
        openBranchInHistory('feature/login', (tab) => {
            order.push(`tab:${tab}:${pendingBranch.value}`)
        })
        expect(order).toEqual(['tab:history:feature/login'])
        expect(consumePendingBranchNav()).toBe('feature/login')
        expect(pendingBranch.value).toBe('')
    })
})
