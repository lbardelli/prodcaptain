// The webview bundle's entry (dist/webview.js, browser/IIFE). Both views load
// it: the body's data-view says which. Only here is the screens' host
// interface bound to VS Code (ADR-017).
import '@xyflow/react/dist/style.css';
import './tokens.css';
import './styles.css';
import { createRoot } from 'react-dom/client';
import { App } from './App';
import { Sidebar } from './Sidebar';
import type { VsCodeApi } from './protocol';

declare function acquireVsCodeApi(): VsCodeApi;

const root = document.getElementById('root');
if (root) {
  const api = acquireVsCodeApi();
  createRoot(root).render(document.body.dataset.view === 'sidebar' ? <Sidebar api={api} /> : <App api={api} />);
}
