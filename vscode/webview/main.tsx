// The webview bundle's entry (dist/webview.js, browser/IIFE): it mounts the
// app into the page the shim's panel serves.
import '@xyflow/react/dist/style.css';
import './run.css';
import { createRoot } from 'react-dom/client';
import { App } from './App';
import type { VsCodeApi } from './protocol';

declare function acquireVsCodeApi(): VsCodeApi;

const root = document.getElementById('root');
if (root) {
  createRoot(root).render(<App api={acquireVsCodeApi()} />);
}
