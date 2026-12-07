import { mkdtemp, mkdir, rm, writeFile } from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'

import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import {
  checkBundle,
  entryFilesFromHtml,
  initialSet,
  isForbiddenInInitialSet,
  staticImportsOf,
} from './check-initial-chunks.mjs'

/**
 * Writes a fake Vite output directory. `chunks` maps a dist-relative file to its code and sources (the sourcemap
 * `sources` list). `html` is index.html.
 */
async function writeDist(dir, { html, chunks }) {
  await writeFile(path.join(dir, 'index.html'), html)
  for (const [file, { code, sources = [] }] of Object.entries(chunks)) {
    await mkdir(path.dirname(path.join(dir, file)), { recursive: true })
    await writeFile(path.join(dir, file), code)
    await writeFile(path.join(dir, `${file}.map`), JSON.stringify({ sources }))
  }
}

const ENTRY_HTML = `<!doctype html><html><head>
<link rel="stylesheet" href="/assets/app.css">
<link rel="modulepreload" crossorigin href="/assets/vendor.js">
<script type="module" crossorigin src="/assets/entry.js"></script>
<script src="/assets/classic.js"></script>
</head><body></body></html>`

const LAZY_MAP_SOURCE = '../node_modules/lucide-react/dist/esm/dynamicIconImports.mjs'
const LUCIDE_ICON_SOURCE = '../node_modules/lucide-react/dist/esm/icons/gift.mjs'

describe('isForbiddenInInitialSet', () => {
  it.each([
    [LAZY_MAP_SOURCE, true],
    ['node_modules/lucide-react/dist/esm/DynamicIcon.mjs', true],
    ['node_modules/lucide-react/dynamic.mjs', true],
    [LUCIDE_ICON_SOURCE, false],
    ['node_modules/lucide-react/dist/esm/Icon.mjs', false],
    ['src/components/DynamicIconsPanel.tsx', false],
    ['node_modules/@radix-ui/react-dialog/dist/index.mjs', false],
  ])('classifies %s as forbidden=%s', (source, forbidden) => {
    expect(isForbiddenInInitialSet(source)).toBe(forbidden)
  })
})

describe('entryFilesFromHtml', () => {
  it('lists module scripts and module preloads, and ignores classic scripts and stylesheets', () => {
    expect(entryFilesFromHtml(ENTRY_HTML).sort()).toEqual(['assets/entry.js', 'assets/vendor.js'])
  })

  it('matches tag and attribute names in any case, as HTML does', () => {
    const html =
      '<SCRIPT TYPE="module" SRC="/assets/entry.js"></SCRIPT><LINK REL="modulepreload" HREF="/assets/vendor.js">'
    expect(entryFilesFromHtml(html).sort()).toEqual(['assets/entry.js', 'assets/vendor.js'])
  })
})

describe('staticImportsOf', () => {
  it('finds static imports and re-exports, and skips dynamic import()', () => {
    const code = 'import{a}from"./a.js";import"./b.js";export{c}from"./c.js";const d=import("./lazy.js");'
    expect(staticImportsOf(code)).toEqual(['./a.js', './b.js', './c.js'])
  })
})

describe('checkBundle', () => {
  let dir

  beforeEach(async () => {
    dir = await mkdtemp(path.join(os.tmpdir(), 'initial-chunks-'))
  })

  afterEach(async () => {
    await rm(dir, { recursive: true, force: true })
  })

  it('follows static imports transitively, not dynamic imports', async () => {
    await writeDist(dir, {
      html: ENTRY_HTML,
      chunks: {
        'assets/vendor.js': { code: '' },
        'assets/entry.js': { code: 'import{x}from"./shared.js";import("./lazy.js")' },
        'assets/shared.js': { code: '' },
        'assets/lazy.js': { code: '' },
      },
    })

    const set = await initialSet(dir)
    expect([...set.keys()].sort()).toEqual(['assets/entry.js', 'assets/shared.js', 'assets/vendor.js'])
  })

  it('passes when the icon map is only reachable through a dynamic import', async () => {
    await writeDist(dir, {
      html: ENTRY_HTML,
      chunks: {
        'assets/vendor.js': { code: '' },
        'assets/entry.js': { code: 'import("./lucide-glyph.js")', sources: ['src/main.tsx'] },
        'assets/lucide-glyph.js': { code: '', sources: [LAZY_MAP_SOURCE] },
      },
    })

    const result = await checkBundle({ distDir: dir })
    expect(result.failures).toEqual([])
  })

  it('fails when the icon map is in an initial chunk, even though its name is minified away', async () => {
    await writeDist(dir, {
      html: ENTRY_HTML,
      chunks: {
        'assets/vendor.js': { code: '', sources: [LAZY_MAP_SOURCE] },
        'assets/entry.js': { code: 'let a=1', sources: ['src/main.tsx'] },
      },
    })

    const result = await checkBundle({ distDir: dir })
    expect(result.failures).toEqual([`assets/vendor.js contains ${LAZY_MAP_SOURCE}`])
  })

  it('fails when DynamicIcon is pulled into an initial chunk through a static import', async () => {
    await writeDist(dir, {
      html: ENTRY_HTML,
      chunks: {
        'assets/vendor.js': { code: '' },
        'assets/entry.js': { code: 'import{d}from"./dyn.js"', sources: ['src/main.tsx'] },
        'assets/dyn.js': { code: '', sources: ['node_modules/lucide-react/dist/esm/DynamicIcon.mjs'] },
      },
    })

    const result = await checkBundle({ distDir: dir })
    expect(result.failures).toEqual(['assets/dyn.js contains node_modules/lucide-react/dist/esm/DynamicIcon.mjs'])
  })

  it('allows statically imported per-icon modules in the initial set', async () => {
    await writeDist(dir, {
      html: ENTRY_HTML,
      chunks: {
        'assets/vendor.js': { code: '' },
        'assets/entry.js': { code: '', sources: [LUCIDE_ICON_SOURCE] },
      },
    })

    const result = await checkBundle({ distDir: dir })
    expect(result.failures).toEqual([])
  })

  it('treats a chunk with no sourcemap as having no sources', async () => {
    await writeDist(dir, {
      html: ENTRY_HTML,
      chunks: {
        'assets/vendor.js': { code: '' },
        'assets/entry.js': { code: '' },
      },
    })
    await rm(path.join(dir, 'assets/entry.js.map'))

    const result = await checkBundle({ distDir: dir })
    expect(result.failures).toEqual([])
  })

  it('reports growth of the initial JavaScript beyond the bound against a baseline', async () => {
    const baseline = await mkdtemp(path.join(os.tmpdir(), 'initial-chunks-base-'))
    try {
      await writeDist(baseline, {
        html: ENTRY_HTML,
        chunks: { 'assets/vendor.js': { code: 'x'.repeat(100) }, 'assets/entry.js': { code: 'y'.repeat(100) } },
      })
      await writeDist(dir, {
        html: ENTRY_HTML,
        chunks: { 'assets/vendor.js': { code: 'x'.repeat(100) }, 'assets/entry.js': { code: 'y'.repeat(100 + 2048) } },
      })

      const within = await checkBundle({ distDir: dir, baselineDir: baseline, maxGrowthBytes: 4096 })
      expect(within.failures).toEqual([])
      expect(within.baselineBytes).toBe(200)

      const over = await checkBundle({ distDir: dir, baselineDir: baseline, maxGrowthBytes: 1024 })
      expect(over.failures).toEqual(['initial JavaScript grew by 2048 bytes, bound is 1024'])
    } finally {
      await rm(baseline, { recursive: true, force: true })
    }
  })

  it('reports shrinkage without failing', async () => {
    const baseline = await mkdtemp(path.join(os.tmpdir(), 'initial-chunks-base-'))
    try {
      await writeDist(baseline, {
        html: ENTRY_HTML,
        chunks: { 'assets/vendor.js': { code: 'x'.repeat(5000) }, 'assets/entry.js': { code: '' } },
      })
      await writeDist(dir, {
        html: ENTRY_HTML,
        chunks: { 'assets/vendor.js': { code: 'x'.repeat(100) }, 'assets/entry.js': { code: '' } },
      })

      const result = await checkBundle({ distDir: dir, baselineDir: baseline })
      expect(result.failures).toEqual([])
    } finally {
      await rm(baseline, { recursive: true, force: true })
    }
  })
})
