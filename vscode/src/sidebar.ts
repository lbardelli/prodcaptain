// The sidebar: a native TreeView of the tree `prodcaptain home --json` builds.
// Go decides every item and the actions each allows; this only draws them.
import * as vscode from 'vscode';

/** An action a view model allows: its CLI command, as argv after the binary. */
export interface ViewAction {
  id: string;
  argv: string[];
  params?: { name: string; required: boolean; default?: string }[];
}

/** One item of home's sidebar tree. */
export interface SidebarItem {
  id: string;
  label: string;
  kind: string;
  status?: string;
  run_id?: string;
  actions: ViewAction[];
  children?: SidebarItem[];
}

/** The parts of `prodcaptain home --json` the sidebar reads. */
export interface HomeSnapshot {
  sidebar?: SidebarItem[];
  setup?: { message: string; fix: string };
}

/**
 * The item's context value: its kind, then each action ID between colons,
 * so a menu's when clause can show an action only where Go allows it.
 */
export function contextValue(item: SidebarItem): string {
  return `${item.kind}|:${item.actions.map((a) => a.id).join(':')}:`;
}

export class Sidebar implements vscode.TreeDataProvider<SidebarItem> {
  private items: SidebarItem[] = [];
  private readonly changed = new vscode.EventEmitter<SidebarItem | undefined>();
  readonly onDidChangeTreeData = this.changed.event;
  view: vscode.TreeView<SidebarItem> | undefined;
  /** Several runs may be selected, so stop, abandon and delete act on them all. */
  readonly canSelectMany = true;

  /** Shows a new snapshot, or a message when there is no tree to show. */
  update(home: HomeSnapshot | undefined, message?: string): void {
    this.items = home?.sidebar ?? [];
    if (this.view) {
      this.view.message = message ?? (home?.setup ? `${home.setup.message}. Fix: ${home.setup.fix}` : undefined);
    }
    this.changed.fire(undefined);
  }

  get roots(): readonly SidebarItem[] {
    return this.items;
  }

  getChildren(item?: SidebarItem): SidebarItem[] {
    return item ? (item.children ?? []) : this.items;
  }

  getTreeItem(item: SidebarItem): vscode.TreeItem {
    const collapsible = item.children !== undefined
      ? vscode.TreeItemCollapsibleState.Expanded
      : vscode.TreeItemCollapsibleState.None;
    const t = new vscode.TreeItem(item.label, collapsible);
    t.id = item.id;
    t.description = item.status;
    t.contextValue = contextValue(item);
    if (item.kind === 'run' && item.run_id) {
      t.command = { command: 'prodcaptain.openRun', title: 'Open Run', arguments: [item] };
    }
    return t;
  }

  dispose(): void {
    this.changed.dispose();
  }
}
