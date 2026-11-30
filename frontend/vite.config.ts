// Vite config of the frontend: the Desktop build (dist/, embedded by Wails; the core
// alone) and the web build (dist-web/, VITE_PLATFORM=web) with the extension when one
// is laid in at src/enterprise; build-tier and version stamps; the dev server.
import { defineConfig, normalizePath, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'
import { execSync } from 'child_process'
import fs from 'fs'
import path from 'path'

// An extension's frontend, laid in at src/enterprise: a development
// link to its checkout or a copy for its build. Through a link its files must
// resolve as if they were here, or their imports of npm packages look for
// node_modules next to its checkout and fail (preserveSymlinks).
const ENTERPRISE_DIR = path.resolve(__dirname, 'src/enterprise')
const enterpriseIsLink = (() => {
  try {
    return fs.lstatSync(ENTERPRISE_DIR).isSymbolicLink()
  } catch {
    return false
  }
})()

/**
 * Desktop runs the core alone: main.ts installs no extension there, and a
 * build that is not the web one does not even carry it. The loader's glob is replaced by
 * "no extension", and a module of src/enterprise that reaches such a build anyway (an
 * import the boundary lint missed) fails it. The overlay may stay laid in meanwhile.
 */
function coreOnlyOutsideWeb(isWebBuild: boolean): Plugin {
  // Vite's module ids are posix paths on every OS (C:/… on Windows): compare like with like.
  const loader = normalizePath(path.resolve(__dirname, 'src/extensions/load.ts'))
  const roots = [normalizePath(ENTERPRISE_DIR)]
  try {
    roots.push(normalizePath(fs.realpathSync(ENTERPRISE_DIR)))
  } catch {
    // Nothing laid in.
  }
  const inExtension = (file: string) => roots.some((root) => file === root || file.startsWith(`${root}/`))
  return {
    name: 'vorp-core-only-outside-web',
    enforce: 'pre',
    load(id) {
      if (isWebBuild) return null
      const file = normalizePath(id.split('?', 1)[0])
      // The same exports as src/extensions/load.ts: change both together.
      if (file === loader) return 'export function laidInExtension() {\n  return null\n}\n'
      if (inExtension(file)) {
        this.error(`${file}: an extension's module in a build that is not the web one — Desktop runs the core alone`)
      }
      return null
    },
  }
}

// The pages an extension adds to the web build, each an HTML entry in
// src/enterprise/pages/. They are served at the root, where the extension's
// server side names them.
function enterprisePages(): Record<string, string> {
  const dir = path.join(ENTERPRISE_DIR, 'pages')
  if (!fs.existsSync(dir)) return {}
  return Object.fromEntries(
    fs.readdirSync(dir)
      .filter((name) => name.endsWith('.html'))
      .map((name) => [name.slice(0, -'.html'.length), path.join(dir, name)]),
  )
}

/**
 * Serves the extension's pages at the root: the build emits them at the bundle root
 * instead of src/enterprise/pages/, and the dev server redirects /kubectl-renew.html
 * to src/enterprise/pages/kubectl-renew.html (a redirect, not a rewrite: the page's
 * relative script path must resolve against its real directory).
 */
function enterprisePagesAtRoot(pages: Record<string, string>): Plugin {
  const names = new Set(Object.keys(pages).map((name) => `${name}.html`))
  return {
    name: 'vorp-enterprise-pages-at-root',
    // After vite:build-html, which adds the HTML assets to the bundle in its own
    // generateBundle: before it there is nothing to rename.
    enforce: 'post',
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const [pathname, query] = (req.url ?? '').split('?', 2)
        if (!names.has(pathname.slice(1))) return next()
        res.statusCode = 302
        res.setHeader('Location', `/src/enterprise/pages${pathname}${query === undefined ? '' : `?${query}`}`)
        res.end()
      })
    },
    generateBundle(_options, bundle) {
      for (const asset of Object.values(bundle)) {
        const base = path.basename(asset.fileName)
        if (asset.type === 'asset' && names.has(base) && asset.fileName !== base) {
          asset.fileName = base
        }
      }
    },
  }
}

// The version comes from git tags (there is no VERSION file since 2026-10-23):
// VORP_APP_VERSION is set by the Makefile and by any other build that knows
// the release tag; a bare `vite dev`/`vite build` falls back to the nearest
// vX.Y.Z tag, as the Makefile does. Read once at
// config load so `vite dev` and production builds inject it via `define`.
function nearestTagVersion(): string {
  try {
    return execSync("git describe --tags --abbrev=0 --match 'v[0-9]*.[0-9]*.[0-9]*'", {
      cwd: __dirname,
      stdio: ['ignore', 'pipe', 'ignore'],
    })
      .toString()
      .trim()
      .replace(/^v/, '')
  } catch {
    return ''
  }
}
const appVersion = process.env.VORP_APP_VERSION || nearestTagVersion() || 'dev'

export default defineConfig(({ mode }) => {
  const isWebBuild = process.env.VITE_PLATFORM === 'web'
  const isProd = mode === 'production'
  const isDebugBuild = !!process.env.VITE_DEBUG_BUILD
  // Desktop has no pages of its own: only the web build carries an extension's.
  const pages = isWebBuild ? enterprisePages() : {}

  return {
    plugins: [
      tailwindcss(),
      vue(),
      coreOnlyOutsideWeb(isWebBuild),
      enterprisePagesAtRoot(pages),
      // Note: vite-plugin-obfuscator (javascript-obfuscator) was removed.
      // It breaks Vue SFC reactivity — controlFlowFlattening corrupts compiled
      // render functions, stringArray breaks Tailwind CSS classes.
      // Production hardening: esbuild minification + console.log stripping
      // + terser mangle (via build.minify) is sufficient for web apps.
    ],
    define: {
      __VUE_OPTIONS_API__: true,
      __VUE_PROD_DEVTOOLS__: false,
      __VUE_PROD_HYDRATION_MISMATCH_DETAILS__: false,
      'import.meta.env.VITE_APP_VERSION': JSON.stringify(appVersion),
    },
    resolve: {
      alias: {
        '@': path.resolve(__dirname, './src'),
        // Stub Wails runtime in web builds
        ...(isWebBuild && {
          '../../../wailsjs/runtime/runtime': path.resolve(__dirname, './src/services/adapters/wails-stub.ts'),
        }),
      },
      preserveSymlinks: enterpriseIsLink,
    },
    // Monaco worker configuration
    optimizeDeps: {
      // The entries lib/monacoWorker.ts imports, not the whole package.
      include: [
        'monaco-editor/editor',
        'monaco-editor/features/register.all',
        'monaco-editor/languages/definitions/yaml/register',
        'monaco-editor/languages/definitions/markdown/register',
      ],
    },
    // Include Monaco fonts
    assetsInclude: ['**/*.ttf'],
    build: {
      outDir: isWebBuild ? 'dist-web' : 'dist',
      // Production: use terser for minification + console stripping.
      // esbuild.pure on top-level overrides Vite's default esbuild config,
      // breaking Vue SFC compilation. Terser is safer — processes after Vue compile.
      ...(isProd && {
        minify: 'terser' as const,
        terserOptions: {
          compress: {
            // Debug builds keep console.* (needed for debugLogger override)
            drop_console: !isDebugBuild,
            drop_debugger: true,
          },
        },
      }),
      rollupOptions: {
        // The web build carries the extension's pages too (they must work when
        // the UI itself is blocked); Desktop keeps the one entry.
        ...(isWebBuild && {
          input: {
            main: path.resolve(__dirname, 'index.html'),
            ...pages,
          },
        }),
        output: {
          manualChunks(id: string) {
            // Vite's dynamic-import preload helper is a virtual module shared by
            // every chunk that lazy-loads something. Left to rollup it gets
            // parked in whichever chunk it pleases — in practice the monaco one,
            // being the largest — and the ENTRY then statically imports the
            // monaco chunk just to reach the helper. That single edge is enough
            // for vite to emit <link rel="modulepreload"> for 4 MB into
            // index.html, and the document cannot finish loading until it has
            // been fetched and evaluated. Giving the helper its own chunk is
            // what keeps monaco off the boot path; the source-level split (async
            // YamlEditor) is necessary but on its own does nothing.
            if (id.includes('vite/preload-helper')) {
              return 'vite-preload-helper'
            }
            // The editor itself in a chunk of its own, loaded with the first editor
            if (id.includes('node_modules/monaco-editor')) {
              return 'monaco-editor'
            }
            return undefined
          },
        },
      },
    },
    server: {
      // Allow serving Monaco assets from root node_modules (2 levels up from vorp/frontend)
      fs: {
        allow: ['../..'],
      },
      // For web dev mode, proxy to Scout gRPC-Web endpoint
      proxy: isWebBuild
        ? {
            '/scout.v1': {
              target: 'http://localhost:9000',
              changeOrigin: true,
            },
          }
        : undefined,
    },
  }
})
