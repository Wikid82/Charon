#!/usr/bin/env node
/**
 * Bundle gate for the lazy Lucide icon map (see vite.config.ts `isLazyLucide`).
 *
 * Usage: node scripts/check-initial-chunks.mjs --dist <dir> [--baseline <dir>] [--max-growth-bytes <n>]
 *
 * The "initial set" is every <script type="module"> and <link rel="modulepreload"> in <dist>/index.html, plus their
 * static imports, followed transitively. Dynamic import() calls are not followed, so lazy chunks are not part of it.
 *
 * Checks, all by module identity from each chunk's sourcemap `sources` (not by searching minified text):
 *   1. No initial chunk contains the icon map, the `lucide-react/dynamic` entry or DynamicIcon.
 *   2. The total size of the initial JavaScript does not grow by more than the bound against --baseline.
 *
 * Exit status is 0 when both pass and 1 otherwise.
 */
import { readFile } from 'node:fs/promises'
import console from 'node:console'
import path from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

/** Default allowed growth of initial JS, in bytes (10 KiB), well below the ~150 KB icon map. */
const DEFAULT_MAX_GROWTH_BYTES = 10 * 1024

/**
 * Lucide modules that must not be in the initial set. Per-icon modules are not listed: a per-icon module can only
 * reach the initial set through a static import in app code, and the size check bounds that case.
 * Kept identical to `isLazyLucide` in vite.config.ts.
 */
export const isForbiddenInInitialSet = (source) =>
  source.includes('node_modules/lucide-react/') &&
  (source.includes('dynamicIconImports') || source.includes('DynamicIcon') || source.includes('/lucide-react/dynamic'))

/** Extracts the attribute value of an HTML start tag, or undefined. */
function attribute(tag, name) {
  const match = new RegExp(`\\s${name}="([^"]*)"`, 'i').exec(tag)
  return match ? match[1] : undefined
}

/** Returns the entry scripts and module preloads listed in index.html, as paths relative to the dist directory. */
export function entryFilesFromHtml(html) {
  const files = []
  // Tag and attribute names are case-insensitive in HTML, so the patterns are too.
  for (const tag of html.match(/<script\b[^>]*>/gi) ?? []) {
    const src = attribute(tag, 'src')
    if (src && attribute(tag, 'type') === 'module') {
      files.push(src)
    }
  }
  for (const tag of html.match(/<link\b[^>]*>/gi) ?? []) {
    const href = attribute(tag, 'href')
    if (href && attribute(tag, 'rel') === 'modulepreload') {
      files.push(href)
    }
  }
  return files.map((file) => file.replace(/^\//, ''))
}

/** Returns the specifiers of the static imports of a chunk (`import … from "./x"`, `import "./x"`, `export … from`). */
export function staticImportsOf(code) {
  const specifiers = []
  const pattern = /(?:\bfrom|\bimport)\s*"(\.{1,2}\/[^"]+)"/g
  for (const match of code.matchAll(pattern)) {
    specifiers.push(match[1])
  }
  return specifiers
}

/**
 * Collects the initial set: the entry files and their static imports, transitively.
 * @returns Map of dist-relative file path to its source text
 */
export async function initialSet(distDir) {
  const html = await readFile(path.join(distDir, 'index.html'), 'utf8')
  const queue = entryFilesFromHtml(html)
  const seen = new Map()
  while (queue.length > 0) {
    const relative = queue.shift()
    if (seen.has(relative)) {
      continue
    }
    const code = await readFile(path.join(distDir, relative), 'utf8')
    seen.set(relative, code)
    for (const specifier of staticImportsOf(code)) {
      queue.push(path.posix.normalize(path.posix.join(path.posix.dirname(relative), specifier)))
    }
  }
  return seen
}

/** Reads the module sources listed in a chunk's sourcemap, or an empty list when it has none. */
async function sourcesOf(distDir, relative) {
  try {
    const map = JSON.parse(await readFile(path.join(distDir, `${relative}.map`), 'utf8'))
    return Array.isArray(map.sources) ? map.sources : []
  } catch {
    return []
  }
}

/** Sums the byte size of every file in the initial set. */
export async function initialBytes(distDir, set) {
  let total = 0
  for (const relative of set.keys()) {
    total += (await readFile(path.join(distDir, relative))).byteLength
  }
  return total
}

/** Runs both checks and returns the findings. An empty `failures` list means the gate passes. */
export async function checkBundle({ distDir, baselineDir, maxGrowthBytes = DEFAULT_MAX_GROWTH_BYTES }) {
  const set = await initialSet(distDir)
  const failures = []

  for (const relative of set.keys()) {
    for (const source of await sourcesOf(distDir, relative)) {
      if (isForbiddenInInitialSet(source)) {
        failures.push(`${relative} contains ${source}`)
      }
    }
  }

  const bytes = await initialBytes(distDir, set)
  let baselineBytes = null
  if (baselineDir) {
    baselineBytes = await initialBytes(baselineDir, await initialSet(baselineDir))
    const growth = bytes - baselineBytes
    if (growth > maxGrowthBytes) {
      failures.push(`initial JavaScript grew by ${growth} bytes, bound is ${maxGrowthBytes}`)
    }
  }

  return { files: [...set.keys()], bytes, baselineBytes, failures }
}

function parseArgs(argv) {
  const options = { distDir: 'dist', baselineDir: undefined, maxGrowthBytes: DEFAULT_MAX_GROWTH_BYTES }
  for (let i = 0; i < argv.length; i += 2) {
    const value = argv[i + 1]
    if (argv[i] === '--dist') options.distDir = value
    else if (argv[i] === '--baseline') options.baselineDir = value
    else if (argv[i] === '--max-growth-bytes') options.maxGrowthBytes = Number(value)
    else throw new Error(`unknown argument ${argv[i]}`)
  }
  return options
}

const isMain = process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)
if (isMain) {
  try {
    const options = parseArgs(process.argv.slice(2))
    const result = await checkBundle({
      distDir: options.distDir,
      baselineDir: options.baselineDir,
      maxGrowthBytes: options.maxGrowthBytes,
    })
    console.log(`initial set: ${result.files.length} files, ${result.bytes} bytes`)
    if (result.baselineBytes !== null) {
      console.log(`baseline:    ${result.baselineBytes} bytes, growth ${result.bytes - result.baselineBytes} bytes`)
    }
    if (result.failures.length > 0) {
      console.error('FAIL:')
      for (const failure of result.failures) console.error(`  ${failure}`)
      process.exit(1)
    }
    console.log(
      result.baselineBytes !== null
        ? 'PASS: no lazy Lucide module in the initial set, growth within bound'
        : 'PASS: no lazy Lucide module in the initial set (no --baseline given, growth not checked)',
    )
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error))
    process.exit(1)
  }
}
