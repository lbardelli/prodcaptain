// Builds the extension's two bundles (ADR-007): the shim, Node/CJS for VS
// Code's extension host, with the vscode module left to the host; and the
// webview, browser/IIFE, with React in it, which the panel loads from dist/,
// with the styles it imports beside it in webview.css.
import { build } from 'esbuild';

await Promise.all([
  build({
    entryPoints: ['src/extension.ts'],
    bundle: true,
    outfile: 'dist/extension.js',
    platform: 'node',
    format: 'cjs',
    target: 'node20',
    external: ['vscode'],
    sourcemap: true,
    logLevel: 'warning',
  }),
  build({
    entryPoints: ['webview/main.tsx'],
    bundle: true,
    outfile: 'dist/webview.js',
    platform: 'browser',
    format: 'iife',
    target: 'es2022',
    jsx: 'automatic',
    define: { 'process.env.NODE_ENV': '"production"' },
    minify: true,
    logLevel: 'warning',
  }),
]);
