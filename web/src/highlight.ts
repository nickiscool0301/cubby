import type { HighlighterCore, ThemedToken } from 'shiki/core'

// Only a handful of common languages; each is its own lazy chunk.
const loaders: Record<string, () => Promise<{ default: unknown }>> = {
  javascript: () => import('@shikijs/langs/javascript'),
  jsx: () => import('@shikijs/langs/jsx'),
  typescript: () => import('@shikijs/langs/typescript'),
  tsx: () => import('@shikijs/langs/tsx'),
  json: () => import('@shikijs/langs/json'),
  python: () => import('@shikijs/langs/python'),
  go: () => import('@shikijs/langs/go'),
  rust: () => import('@shikijs/langs/rust'),
  bash: () => import('@shikijs/langs/bash'),
  yaml: () => import('@shikijs/langs/yaml'),
  html: () => import('@shikijs/langs/html'),
  css: () => import('@shikijs/langs/css'),
  markdown: () => import('@shikijs/langs/markdown'),
  sql: () => import('@shikijs/langs/sql'),
  c: () => import('@shikijs/langs/c'),
  cpp: () => import('@shikijs/langs/cpp'),
  java: () => import('@shikijs/langs/java'),
  swift: () => import('@shikijs/langs/swift'),
  toml: () => import('@shikijs/langs/toml'),
}

let hl: Promise<HighlighterCore> | undefined

/** Returns tokens per line (rendered by React, never as HTML), or null for unsupported languages. */
export async function highlight(code: string, lang: string | undefined): Promise<ThemedToken[][] | null> {
  if (!lang || !loaders[lang]) return null
  hl ??= (async () => {
    const [{ createHighlighterCore }, { createJavaScriptRegexEngine }, theme] = await Promise.all([
      import('shiki/core'),
      import('shiki/engine/javascript'),
      import('@shikijs/themes/github-dark'),
    ])
    return createHighlighterCore({ themes: [theme.default], langs: [], engine: createJavaScriptRegexEngine() })
  })()
  const h = await hl
  if (!h.getLoadedLanguages().includes(lang)) await h.loadLanguage((await loaders[lang]()).default as never)
  return h.codeToTokensBase(code, { lang, theme: 'github-dark' })
}
