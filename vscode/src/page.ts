// The page both webviews load (ADR-017): the panel and the sidebar run the
// same bundle, told apart by the body's data-view. The design system's
// tokens and styles come with the bundle, in dist/webview.css; nothing is
// fetched, and nothing but dist/ loads.
import { randomBytes } from 'node:crypto';
import * as vscode from 'vscode';

export type ViewKind = 'panel' | 'sidebar';

/** The webview options both views use: scripts on, resources from dist/ only. */
export function webviewOptions(extensionUri: vscode.Uri): vscode.WebviewOptions {
  return { enableScripts: true, localResourceRoots: [vscode.Uri.joinPath(extensionUri, 'dist')] };
}

/** A nonce-based CSP, the bundle's styles, and the bundle, for view. */
export function pageHtml(webview: vscode.Webview, extensionUri: vscode.Uri, view: ViewKind): string {
  const nonce = randomBytes(16).toString('base64');
  const dist = (name: string) => webview.asWebviewUri(vscode.Uri.joinPath(extensionUri, 'dist', name)).toString();
  const csp = webview.cspSource;
  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${csp}; style-src ${csp} 'nonce-${nonce}'; script-src 'nonce-${nonce}';">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>ProdCaptain</title>
<link rel="stylesheet" href="${dist('webview.css')}">
</head>
<body data-view="${view}">
<div id="root"></div>
<script nonce="${nonce}" src="${dist('webview.js')}"></script>
</body>
</html>`;
}
