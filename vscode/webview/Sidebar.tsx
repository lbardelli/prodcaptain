// The sidebar (ADR-017): Refresh, Start a run, the navigation, the runs
// grouped as `prodcaptain home --json` groups them, and the live updates'
// state. A setup problem whose fix Go gives as a command, such as importing
// OldFactory's profile, has that command's button under it. Each row shows Go's sentence and at most one worded action, the one
// Go chose. Several runs can be selected, with the keyboard or the mouse,
// and stopped, abandoned or deleted together (J5.9): the shim checks each
// against the latest Home, asks first, and runs one command per run.
import { useEffect, useRef, useState } from 'react';
import type { KeyboardEvent, MouseEvent } from 'react';
import type { BulkAction, Envelope, Route, RunRow, SidebarMessage, VsCodeApi } from './protocol';
import { contractsMain, ToneIcon } from './parts';
import { errorText } from './App';

/** The navigation: each item and the route it opens. Workflows opens Start a run. */
const NAV: [string, Route][] = [
  ['Home', { screen: 'home' }],
  ['Workflows', { screen: 'start' }],
  ['Journeys', { screen: 'journeys' }],
  ['Contracts', { screen: 'contracts' }],
  ['Settings', { screen: 'settings' }],
];

/** What the live updates' state reads as at the sidebar's foot. */
const LIVE: Record<string, string> = { on: 'Live updates on', starting: 'Live updates starting', stopped: 'Live updates stopped', off: 'Not connected' };

/** The words of a row's inline action, when Go chose no main action for it. */
const INLINE: Record<string, string> = { stop: 'Stop', resume: 'Resume', rerun: 'Re-run' };

const BULK: [BulkAction, string][] = [
  ['stop', 'Stop'],
  ['abandon', 'Abandon…'],
  ['delete', 'Delete…'],
];

type Received = Extract<SidebarMessage, { type: 'home' }>;

export function Sidebar({ api }: { api: VsCodeApi }) {
  const [home, setHome] = useState<Received>();
  const [route, setRoute] = useState<Route>();
  const [notice, setNotice] = useState('');
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
  const [anchor, setAnchor] = useState<string>();
  const [menu, setMenu] = useState<{ x: number; y: number; runs: string[] }>();
  const nextId = useRef(1);

  useEffect(() => {
    const onMessage = (e: MessageEvent<SidebarMessage>) => {
      const m = e.data;
      switch (m.type) {
        case 'home':
          setHome(m);
          break;
        case 'route':
          setRoute(m.route);
          break;
        case 'result':
          setNotice(errorText(m.envelope as Envelope));
          break;
        case 'refused':
        case 'failed':
          setNotice(m.message);
          break;
      }
    };
    window.addEventListener('message', onMessage);
    api.postMessage({ type: 'ready' });
    return () => window.removeEventListener('message', onMessage);
  }, [api]);

  const view = home?.home;
  const groups = view?.sidebar.groups ?? [];
  const rows = groups.flatMap((g) => g.runs);
  // A run that left the list leaves the selection.
  const chosen = [...selected].filter((id) => rows.some((r) => r.run_id === id));
  const navigate = (r: Route) => api.postMessage({ type: 'navigate', route: r });
  const open = (r: RunRow) => navigate({ screen: r.workflow === 'journey-builder' && r.display_status === 'waiting' ? 'journeys' : 'run', runId: r.run_id });
  const act = (argv: string[], params?: Record<string, string>) => {
    setNotice('');
    api.postMessage({ type: 'action', argv, ...(params ? { params } : {}), id: nextId.current++ });
  };
  const bulk = (action: BulkAction, runs: string[]) => {
    setMenu(undefined);
    setNotice('');
    api.postMessage({ type: 'bulk', action, runs });
  };

  /** A click: alone it opens the run; with Cmd or Ctrl it toggles it; with Shift it selects a range. */
  const click = (e: MouseEvent, r: RunRow) => {
    if (e.metaKey || e.ctrlKey) {
      toggle(r.run_id);
    } else if (e.shiftKey && anchor) {
      range(anchor, r.run_id);
    } else {
      setSelected(new Set([r.run_id]));
      setAnchor(r.run_id);
      open(r);
    }
  };
  const toggle = (id: string) => {
    const next = new Set(chosen);
    if (next.has(id)) {
      next.delete(id);
    } else {
      next.add(id);
    }
    setSelected(next);
    setAnchor(id);
  };
  const range = (from: string, to: string) => {
    const ids = rows.map((r) => r.run_id);
    const [a, b] = [ids.indexOf(from), ids.indexOf(to)].sort((x, y) => x - y);
    setSelected(new Set(ids.slice(a, b + 1)));
  };
  /** The menu is for the selection, or for the row alone when it is not selected. */
  const openMenu = (x: number, y: number, r: RunRow) => {
    const runs = chosen.includes(r.run_id) ? chosen : [r.run_id];
    if (!chosen.includes(r.run_id)) {
      setSelected(new Set([r.run_id]));
      setAnchor(r.run_id);
    }
    setMenu({ x, y, runs });
  };
  const key = (e: KeyboardEvent<HTMLLIElement>, r: RunRow) => {
    // A key on a control in the row, such as its action's Enter or Space, is
    // the control's own.
    if (e.target !== e.currentTarget) {
      return;
    }
    const items = [...document.querySelectorAll<HTMLLIElement>('.run-row')];
    const at = items.indexOf(e.currentTarget);
    switch (e.key) {
      case 'ArrowDown':
      case 'ArrowUp': {
        e.preventDefault();
        const to = items[at + (e.key === 'ArrowDown' ? 1 : -1)];
        to?.focus();
        if (to && e.shiftKey) {
          range(anchor ?? r.run_id, to.dataset.run!);
        }
        return;
      }
      case ' ':
        e.preventDefault();
        toggle(r.run_id);
        return;
      case 'Enter':
        e.preventDefault();
        open(r);
        return;
      case 'ContextMenu':
      case 'F10':
        if (e.key === 'ContextMenu' || e.shiftKey) {
          e.preventDefault();
          const box = e.currentTarget.getBoundingClientRect();
          openMenu(box.left + 16, box.bottom, r);
        }
        return;
      case 'Escape':
        setMenu(undefined);
        setSelected(new Set());
        return;
    }
  };

  return (
    <div className="sidebar" onClick={() => setMenu(undefined)}>
      <div className="sidebar-head">
        <h1>ProdCaptain</h1>
        <button className="refresh" aria-label="Refresh" title="Refresh" onClick={() => api.postMessage({ type: 'host', command: 'refresh' })}>
          ↻ Refresh
        </button>
      </div>
      <div className="sidebar-start">
        <button className="primary wide start-a-run" onClick={() => navigate({ screen: 'start' })}>
          Start a run
        </button>
      </div>
      <nav aria-label="ProdCaptain">
        {NAV.map(([label, r]) => (
          <button key={label} aria-current={route?.screen === r.screen && route.runId === undefined ? 'page' : undefined} onClick={() => navigate(r)}>
            {label}
            {label === 'Home' && view && view.waiting > 0 ? <span className="pill pill-waiting">{view.waiting}</span> : null}
            {label === 'Contracts' && view?.contracts && view.contracts.need > 0 ? (
              // Not amber: nothing waits for the operator until a run needs the approval (J11.1).
              <span className="pill pill-count" title={view.contracts.line}>
                {view.contracts.need}
              </span>
            ) : null}
          </button>
        ))}
      </nav>
      {home?.message ? (
        <p className="notice" role="alert">
          {home.message}
        </p>
      ) : null}
      {view?.setup?.action ? (
        <div className="sidebar-fix">
          <button className="primary wide fix-action" onClick={() => act(view.setup!.action!)}>
            {view.setup.label ?? 'Fix it'}
          </button>
        </div>
      ) : null}
      {notice ? (
        <p className="notice" role="alert">
          {notice}
        </p>
      ) : null}
      <div className="run-groups">
        {view && groups.length === 0 ? <p className="quiet group-head">No runs yet. Start one above.</p> : null}
        {!home ? <p className="quiet group-head">Loading…</p> : null}
        {groups.map((g) => (
          <section key={g.id} className="run-group" data-group={g.id} aria-labelledby={`group-${g.id}`}>
            <h2 id={`group-${g.id}`} className={`group-head tone-${g.tone}`}>
              {g.label} <span className="quiet">({g.count})</span>
            </h2>
            <ul role="listbox" aria-multiselectable="true" aria-labelledby={`group-${g.id}`}>
              {g.runs.map((r) => (
                <li
                  key={r.run_id}
                  className="run-row"
                  role="option"
                  tabIndex={0}
                  data-run={r.run_id}
                  data-display={r.display_status}
                  aria-selected={chosen.includes(r.run_id)}
                  aria-current={route?.runId === r.run_id ? 'page' : undefined}
                  onClick={(e) => click(e, r)}
                  onKeyDown={(e) => key(e, r)}
                  onContextMenu={(e) => {
                    e.preventDefault();
                    e.stopPropagation();
                    openMenu(e.clientX, e.clientY, r);
                  }}
                >
                  <ToneIcon tone={r.next_step.tone} />
                  <span className="row-main">
                    <span>
                      <strong>{r.title}</strong>
                    </span>
                    <span className="state">{r.state}</span>
                  </span>
                  <Inline row={r} act={act} open={() => open(r)} navigate={navigate} />
                </li>
              ))}
            </ul>
          </section>
        ))}
      </div>
      {menu ? <RowMenu menu={menu} rows={rows} bulk={bulk} /> : null}
      <p className="sidebar-foot live" data-live={home?.live ?? 'off'}>
        {LIVE[home?.live ?? 'off']}
        {home?.live === 'stopped' ? (
          <>
            {' '}
            <button className="link restart-watch" onClick={() => api.postMessage({ type: 'host', command: 'restart-watch' })}>
              Restart
            </button>
          </>
        ) : null}
      </p>
    </div>
  );
}

/**
 * A row's one worded action: Go's inline action, named as its main action
 * when that is the same action; a place (the documents, the question) opens
 * the run there.
 */
function Inline({ row, act, open, navigate }: { row: RunRow; act: (argv: string[], params?: Record<string, string>) => void; open: () => void; navigate: (r: Route) => void }) {
  const main = row.next_step.main;
  if ((row.display_status === 'waiting' || row.waiting) && main) {
    const action = row.actions.find((a) => a.id === main.id);
    return (
      <button
        className="inline-action"
        data-action={main.id}
        onClick={(e) => {
          e.stopPropagation();
          // Add a check opens the run's screen on its form (J1.4, issue 198),
          // and Record outcomes on its criteria not confirmed (J5.7, issue 289).
          if (main.id === 'add_check' || main.id === 'record_outcomes') {
            navigate({ screen: 'run', runId: row.run_id, form: main.id });
            return;
          }
          if (contractsMain(main, act, navigate)) {
            return;
          }
          // Removing a stale registration asks once more, on the run's screen (J5.10, issue 319).
          if (action && main.id !== 'remove_stale') {
            act(action.argv);
          } else {
            open();
          }
        }}
      >
        {main.short}
      </button>
    );
  }
  const inline = row.inline ? row.actions.find((a) => a.id === row.inline) : undefined;
  if (!inline) {
    return null;
  }
  return (
    <button
      className="inline-action"
      data-action={inline.id}
      onClick={(e) => {
        e.stopPropagation();
        act(inline.argv);
      }}
    >
      {main?.id === inline.id ? main.short : (INLINE[inline.id] ?? inline.id)}
    </button>
  );
}

/** The row menu: Stop, Abandon and Delete, each with how many of the runs allow it. */
function RowMenu({ menu, rows, bulk }: { menu: { x: number; y: number; runs: string[] }; rows: RunRow[]; bulk: (a: BulkAction, runs: string[]) => void }) {
  const first = useRef<HTMLButtonElement>(null);
  useEffect(() => first.current?.focus(), []);
  const of = menu.runs.map((id) => rows.find((r) => r.run_id === id)).filter((r) => r !== undefined);
  return (
    <div className="menu context-menu" role="menu" style={{ left: menu.x, top: menu.y }} onClick={(e) => e.stopPropagation()}>
      {BULK.map(([id, label], i) => {
        const n = of.filter((r) => r.actions.some((a) => a.id === id)).length;
        const count = of.length > 1 ? ` (${n} of ${of.length})` : '';
        return (
          <button
            key={id}
            ref={i === 0 ? first : undefined}
            role="menuitem"
            className={id === 'stop' ? `bulk-${id}` : `danger bulk-${id}`}
            data-action={id}
            disabled={n === 0}
            title={n === 0 ? `${of.length > 1 ? 'None of these runs allows' : "This run doesn't allow"} ${id} now.` : undefined}
            onClick={() => bulk(id, menu.runs)}
          >
            {label}
            {count}
          </button>
        );
      })}
    </div>
  );
}
