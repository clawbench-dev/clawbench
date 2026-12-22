import { describe, expect, it, vi, beforeEach } from 'vitest'
import {
    annotateBranchNames,
    annotateBranchNamesIn,
    warmBranchCache,
    clearBranchCache,
    getCachedBranchNames,
    findBranchMatches,
    isBranchBoundary,
} from '@/composables/useBranchAnnotation'
import { setShareToken } from '@/share/shareMode'

vi.mock('@/composables/useLocale', () => ({
    gt: (key: string) => key,
}))

const PROJECT_ROOT = '/home/user/project'

const MOCK_BRANCHES = [
    { name: 'main', isCurrent: true },
    { name: 'feature/login', isCurrent: false },
    { name: 'release/1.2', isCurrent: false },
]

/** Seed the branch cache the way the app does (warmBranchCache at project load). */
async function seedCache(projectRoot: string, payload: Record<string, unknown>) {
    const mockFetch = vi.fn().mockResolvedValue({
        ok: true,
        json: () => Promise.resolve(payload),
    })
    vi.stubGlobal('fetch', mockFetch)
    await warmBranchCache(projectRoot)
    vi.unstubAllGlobals()
}

beforeEach(() => {
    clearBranchCache()
    setShareToken(null)
})

// ── Boundary matching ──

describe('isBranchBoundary', () => {
    it('accepts a name standing alone between spaces', () => {
        const text = '把 main 合并了'
        expect(isBranchBoundary(text, text.indexOf('main'), text.indexOf('main') + 4)).toBe(true)
    })

    it('rejects a name that is part of a longer token', () => {
        for (const text of ['main.go', 'origin/main', 'domain', 'main-hotfix']) {
            const idx = text.indexOf('main')
            expect(isBranchBoundary(text, idx, idx + 4)).toBe(false)
        }
    })

    it('accepts a trailing sentence period but rejects a longer extension', () => {
        const sentence = 'branch is main.'
        expect(isBranchBoundary(sentence, 10, 14)).toBe(true)
        const path = 'branch is main.go'
        expect(isBranchBoundary(path, 10, 14)).toBe(false)
    })
})

describe('findBranchMatches', () => {
    it('finds every boundary-checked occurrence', () => {
        const names = ['main', 'feature/login']
        const matches = findBranchMatches('main 和 feature/login 都改了', names)
        expect(matches.map(m => m.name)).toEqual(['main', 'feature/login'])
    })

    it('does not match a branch name inside a path or a remote ref', () => {
        const matches = findBranchMatches('origin/main 和 main.go', ['main'])
        expect(matches).toEqual([])
    })

    it('prefers the longer name when two overlap', () => {
        const matches = findBranchMatches('看 main-hotfix 分支', ['main', 'main-hotfix'])
        expect(matches.map(m => m.name)).toEqual(['main-hotfix'])
    })
})

// ── annotateBranchNames ──

describe('annotateBranchNames', () => {
    it('wraps a bare branch name in prose in a chip', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const { html } = annotateBranchNames('<p>合并到 feature/login 了</p>', { projectRoot: PROJECT_ROOT })
        expect(html).toContain('class="chat-branch-name"')
        expect(html).toContain('data-branch-name="feature/login"')
        expect(html).toContain('title="git.branchView.chipTitle"')
    })

    it('puts the branch icon button right after the chip (same affordance as the other chips)', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const { html } = annotateBranchNames('<p>合并到 feature/login 了</p>', { projectRoot: PROJECT_ROOT })
        const doc = new DOMParser().parseFromString(html, 'text/html')
        const chip = doc.querySelector('span.chat-branch-name')!
        expect(chip.nextElementSibling?.tagName).toBe('BUTTON')
        const btn = chip.nextElementSibling as HTMLElement
        expect(btn.classList.contains('chat-branch-open-btn')).toBe(true)
        expect(btn.getAttribute('data-branch-name')).toBe('feature/login')
        // The icon is the inline GitBranch svg and stays INSIDE a button, so
        // markInlineSvgs (which skips interactive containers) leaves it alone.
        const svg = btn.querySelector('svg')
        expect(svg).not.toBeNull()
        expect(btn.textContent).toBe('')
    })

    it('does not annotate the branch button SVG text as another branch', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const { html } = annotateBranchNames('<p>main</p>', { projectRoot: PROJECT_ROOT })
        const doc = new DOMParser().parseFromString(html, 'text/html')
        expect(doc.querySelectorAll('.chat-branch-name').length).toBe(1)
        expect(doc.querySelectorAll('.chat-branch-open-btn').length).toBe(1)
    })

    it('annotates a branch name that is also shaped like a path', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const { html } = annotateBranchNames('<p>分支 feature/login 已推送</p>', { projectRoot: PROJECT_ROOT })
        expect(html).toContain('data-branch-name="feature/login"')
    })

    it('leaves a longer token that merely contains the name alone', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const { html } = annotateBranchNames('<p>看 main.go 和 origin/main</p>', { projectRoot: PROJECT_ROOT })
        expect(html).toBe('<p>看 main.go 和 origin/main</p>')
    })

    it('returns the original HTML untouched when the cache is cold', () => {
        const source = '<p>main 分支</p>'
        const { html, detectedBranches } = annotateBranchNames(source, { projectRoot: PROJECT_ROOT })
        expect(html).toBe(source)
        expect(detectedBranches).toEqual([])
    })

    it('annotates nothing when the server cannot view an arbitrary ref', async () => {
        // Older binary: no `refView`, so a chip would open the current branch's
        // history under another branch's name.
        await seedCache(PROJECT_ROOT, { isGit: true, branches: MOCK_BRANCHES })
        const source = '<p>main 分支</p>'
        const { html } = annotateBranchNames(source, { projectRoot: PROJECT_ROOT })
        expect(html).toBe(source)
        expect(getCachedBranchNames(PROJECT_ROOT)).toEqual([])
    })

    it('annotates nothing in a non-git project', async () => {
        await seedCache(PROJECT_ROOT, { isGit: false, branches: [], refView: true })
        const source = '<p>main 分支</p>'
        expect(annotateBranchNames(source, { projectRoot: PROJECT_ROOT }).html).toBe(source)
    })

    it('does not annotate inside an anchor or an external link', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const anchor = '<p><a href="x">main</a></p>'
        expect(annotateBranchNames(anchor, { projectRoot: PROJECT_ROOT }).html).toBe(anchor)
        const ext = '<p><span class="md-external-link" data-href="https://x.test/main">main</span></p>'
        expect(annotateBranchNames(ext, { projectRoot: PROJECT_ROOT }).html).toBe(ext)
    })

    it('does not annotate inside a path chip it already handed over', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const source = '<p><span class="chat-file-path" data-file-path="/p/feature/login">feature/login</span></p>'
        const doc = new DOMParser().parseFromString(source, 'text/html')
        annotateBranchNamesIn(doc, { projectRoot: PROJECT_ROOT })
        // Hand-off marker, not a nested chip: verifyFilePaths decides which one
        // it becomes.
        const chip = doc.querySelector('.chat-file-path')!
        expect(chip.getAttribute('data-branch-name')).toBe('feature/login')
        expect(chip.querySelector('.chat-branch-name')).toBeNull()
    })

    it('skips an annotation-excluded region', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const source = '<div data-no-annotate><p>feature/login</p></div>'
        expect(annotateBranchNames(source, { projectRoot: PROJECT_ROOT }).html)
            .not.toContain('chat-branch-name')
    })

    it('reports the branches it annotated', async () => {
        await seedCache(PROJECT_ROOT, { isGit: true, refView: true, branches: MOCK_BRANCHES })
        const { detectedBranches } = annotateBranchNames('<p>main 和 feature/login</p>', { projectRoot: PROJECT_ROOT })
        expect(detectedBranches.sort()).toEqual(['feature/login', 'main'])
    })
})
