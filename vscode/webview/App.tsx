// The panel's root: it asks the shim for a snapshot when it loads (it reloads
// each time it becomes visible, as retainContextWhenHidden is off), draws the
// screen the snapshot is for, and sends navigation and actions back. The
// route it keeps is the serializer's state; everything else is the latest
// snapshot's. Screens reach their host only through the api they are given
// (ADR-017): the sidebar is its own root, in Sidebar.tsx.
import { useEffect, useRef, useState } from 'react';
import { CIMemo, CIMemory, emptyCIMemo, readAgain, Settings } from './Settings';
import { SetupScreen } from './Setup';
import { Home } from './Home';
import { JourneyBuilder, JourneyReview, JourneysScreen, Navigate } from './Journeys';
import { ContractsReview, ContractsScreen } from './Contracts';
import { Run } from './Run';
import { StartRun } from './Start';
import type { ConfigView, Connection, ContractsView, Envelope, HomeView, HostCommand, PanelMessage, Picked, Route, RunView, SavedCI, SetupView, StartRoute, ViewState, VsCodeApi } from './protocol';
import { ActionOutcomes, ActionResults, Drafts, FileResult, Files, PickerList, Pickers, Send } from './parts';
import { useNarrow } from './narrow';

/** What the screen draws: the latest snapshot, or why the latest read failed. */
type Shown = { route: Route; envelope: Envelope; connection?: Connection; folders?: string[]; navigation?: number } | { route: Route; failure: string };

/** The panel's host: messages to the shim beyond actions. */
export interface Host {
  navigate: Navigate;
  /** Opens a document the run's contracts gate lists, in the editor's diff view. */
  openDoc(runId: string, path: string): void;
  /** Opens a contract document the Contracts screen lists, in the editor. */
  openContract(path: string): void;
  /** Opens a finding of the run's secret-scan review at its line, or says only the scanned tree holds it (issue 322). */
  openFinding(runId: string, place: string): void;
  /** Opens the project that holds this project's contracts, in a window of its own (issue 182). */
  openProject(worktree: string, start?: StartRoute): void;
  command(c: HostCommand): void;
}

/**
 * Where a mount's action ids start: at random, as the webview loads again
 * each time it is shown while an action it sent may still be running, so an
 * id from an earlier load is not given again. It stays below 2^52, leaving
 * room under Number.MAX_SAFE_INTEGER, the largest id the router takes.
 */
export function firstId(): number {
  const [high, low] = crypto.getRandomValues(new Uint32Array(2));
  return (high & 0xfffff) * 2 ** 32 + low;
}

export function App({ api }: { api: VsCodeApi }) {
  const [snapshot, setSnapshot] = useState<Shown>();
  const [notice, setNotice] = useState('');
  // Each answered action's outcome, by the id the webview gave it.
  // Start a run's values, by workflow, kept with the route so they outlast
  // another screen and a reload of the hidden panel (issue 189).
  const kept = useRef<ViewState | undefined>(api.getState());
  // Settings' CI actions, and their outcomes and answers, as the last webview left them (issue 81).
  const saved = kept.current?.ci;
  const [outcomes, setOutcomes] = useState<ReadonlyMap<number, boolean>>(() => new Map(Object.entries(saved?.outcomes ?? {}).map(([id, ok]) => [Number(id), ok])));
  // What each action that succeeded answered, by its id, for a screen that shows it (issue 81).
  const [results, setResults] = useState<ReadonlyMap<number, unknown>>(() => new Map(Object.entries(saved?.results ?? {}).map(([id, r]) => [Number(id), r])));
  // The same two maps as the message handler last left them, which it reads.
  const outcomesNow = useRef<ReadonlyMap<number, boolean>>(outcomes);
  const resultsNow = useRef<ReadonlyMap<number, unknown>>(results);
  // Settings' CI actions, kept here so they outlast Settings: a failed read, another screen or a reload unmounts it (issue 81).
  const ciMemo = useRef<CIMemo>(saved ? { sent: saved.sent, choices: saved.choices, read: new Set(saved.read), last: saved.last, waiting: saved.waiting, restored: saved.waiting } : emptyCIMemo());
  const [, setCIVersion] = useState(0);
  const [lists, setLists] = useState<ReadonlyMap<string, PickerList>>(new Map());
  const [start] = useState(firstId);
  const lastId = useRef(start);
  const narrow = useNarrow();
  const drafts = useRef<Record<string, Record<string, string>>>(kept.current?.drafts ?? {});
  // The hand-off each workflow's form last opened with, so it fills the form once.
  const handoffs = useRef<Record<string, string>>(kept.current?.handoffs ?? {});
  // The workflow of each run start sent and not yet answered, by action id:
  // a start drops its values, even when its outcome comes after a reload.
  const starts = useRef(new Map<number, string>(Object.entries(kept.current?.starts ?? {}).map(([id, workflow]) => [Number(id), workflow])));
  // The navigation whose form the panel last opened: each navigation opens
  // its form once, and a reload of the hidden panel doesn't again (issue 198).
  const opened = useRef<number | undefined>(kept.current?.opened);
  // The form waiting for a file's text, by parameter.
  const choosing = useRef(new Map<string, (r: FileResult) => void>());
  const keep = (route?: Route) => {
    const at = route ?? kept.current?.route;
    if (at) {
      kept.current = {
        route: at,
        ...(Object.keys(drafts.current).length > 0 ? { drafts: drafts.current } : {}),
        ...(Object.keys(handoffs.current).length > 0 ? { handoffs: handoffs.current } : {}),
        ...(starts.current.size > 0 ? { starts: Object.fromEntries(starts.current) } : {}),
        ...(opened.current !== undefined ? { opened: opened.current } : {}),
        ...(ciMemo.current.sent.length > 0 ? { ci: savedCI() } : {}),
      };
      api.setState(kept.current);
    }
  };

  // What a reload keeps of Settings' CI actions.
  const savedCI = (): SavedCI => {
    const memo = ciMemo.current;
    const of = <T,>(m: ReadonlyMap<number, T>) => Object.fromEntries(memo.sent.filter((id) => m.has(id)).map((id) => [String(id), m.get(id)!]));
    return { sent: memo.sent, choices: memo.choices, read: [...memo.read], last: memo.last, waiting: memo.waiting, outcomes: of(outcomesNow.current), results: of(resultsNow.current) };
  };
  const ciChanged = () => {
    setCIVersion((v) => v + 1);
    keep();
  };

  useEffect(() => {
    const onMessage = (e: MessageEvent<PanelMessage>) => {
      const m = e.data;
      switch (m.type) {
        case 'snapshot': {
          keep(m.route);
          const memo = ciMemo.current;
          // A CI action restored from an earlier load that the panel no longer runs or holds will never answer, as after a reload of the window: it waits no more.
          if (memo.restored && memo.waiting && memo.last !== undefined && !outcomesNow.current.has(memo.last) && !(m.pending ?? []).includes(memo.last)) {
            memo.waiting = false;
            ciChanged();
          }
          if (m.route.screen === 'settings' && !m.envelope.error) {
            readAgain(memo, m.envelope.result as ConfigView, resultsNow.current, outcomesNow.current);
            ciChanged();
          }
          setSnapshot({ route: m.route, envelope: m.envelope, connection: m.connection, folders: m.folders, navigation: m.navigation });
          break;
        }
        case 'snapshot-failed':
          // Nothing of an earlier snapshot stays drawn: its actions may no
          // longer be allowed. The route is kept all the same, as the shim
          // keeps it, so a restored panel reads it again.
          keep(m.route);
          setSnapshot({ route: m.route, failure: m.message });
          break;
        case 'file-chosen':
          chosen(m.param, !m.envelope ? undefined : m.envelope.error ? { failure: errorText(m.envelope) } : (m.envelope.result as { name: string; text: string }));
          break;
        case 'file-failed':
          chosen(m.param, { failure: m.message });
          break;
        case 'picked':
          listed(m.kind, m.envelope.error ? { failure: errorText(m.envelope) } : { items: m.envelope.result as Picked[] });
          break;
        case 'pick-failed':
          listed(m.kind, { failure: m.message });
          break;
        case 'result':
          setNotice(m.envelope.error ? errorText(m.envelope) : '');
          answered(m.id, !m.envelope.error);
          if (m.id !== undefined && !m.envelope.error) {
            resultsNow.current = new Map(resultsNow.current).set(m.id, m.envelope.result);
            setResults(resultsNow.current);
          }
          if (m.id !== undefined && ciMemo.current.sent.includes(m.id)) {
            keep();
          }
          if (m.id !== undefined && starts.current.has(m.id)) {
            const started = starts.current.get(m.id)!;
            starts.current.delete(m.id);
            if (!m.envelope.error) {
              // A run that started drops its values and its hand-off, so the
              // next hand-off for that workflow prefills the form again.
              const { [started]: _draft, ...rest } = drafts.current;
              const { [started]: _handoff, ...others } = handoffs.current;
              drafts.current = rest;
              handoffs.current = others;
            }
            keep();
          }
          break;
        case 'refused':
        case 'failed':
          setNotice(m.message);
          answered(m.id, false);
          if (m.id !== undefined && ciMemo.current.sent.includes(m.id)) {
            keep();
          }
          // A start that was refused or failed keeps its values.
          if (m.id !== undefined && starts.current.delete(m.id)) {
            keep();
          }
          break;
      }
      // What the outcome needs is kept: the panel holds it no longer.
      if ((m.type === 'result' || m.type === 'refused' || m.type === 'failed') && m.id !== undefined) {
        api.postMessage({ type: 'received', id: m.id });
      }
    };
    // An outcome without an id answers no action the webview can tell.
    const answered = (id: number | undefined, ok: boolean) => {
      if (id !== undefined) {
        outcomesNow.current = new Map(outcomesNow.current).set(id, ok);
        setOutcomes(outcomesNow.current);
      }
    };
    const listed = (kind: string, list: PickerList) => setLists((l) => new Map(l).set(kind, list));
    const chosen = (param: string, r: FileResult) => {
      const done = choosing.current.get(param);
      choosing.current.delete(param);
      done?.(r);
    };
    window.addEventListener('message', onMessage);
    api.postMessage({ type: 'ready' });
    return () => window.removeEventListener('message', onMessage);
  }, [api]);

  const send: Send = (argv, params, folder) => {
    const id = ++lastId.current;
    if (argv[0] === 'run' && argv[1] !== undefined) {
      starts.current.set(id, argv[1]);
      keep();
    }
    api.postMessage({ type: 'action', argv, ...(params ? { params } : {}), id, ...(folder ? { folder } : {}) });
    return id;
  };
  const files = {
    choose: (param: string, done: (r: FileResult) => void) => {
      choosing.current.set(param, done);
      api.postMessage({ type: 'choose-file', param });
    },
  };
  const draftsOf = {
    get: (workflow: string) => drafts.current[workflow],
    applied: (workflow: string) => handoffs.current[workflow],
    apply: (workflow: string, handoff: string) => {
      handoffs.current = { ...handoffs.current, [workflow]: handoff };
      keep();
    },
    set: (workflow: string, values: Record<string, string>) => {
      drafts.current = { ...drafts.current, [workflow]: values };
      keep();
    },
  };
  const ask = (kind: string) => {
    setLists((l) => new Map(l).set(kind, 'reading'));
    api.postMessage({ type: 'pick', kind });
  };
  const host: Host = {
    navigate: (route) => api.postMessage({ type: 'navigate', route }),
    openDoc: (runId, path) => api.postMessage({ type: 'open-doc', runId, path }),
    openContract: (path) => api.postMessage({ type: 'open-contract', path }),
    openFinding: (runId, place) => api.postMessage({ type: 'open-finding', runId, place }),
    openProject: (worktree, start) => api.postMessage(start ? { type: 'open-project', worktree, start } : { type: 'open-project', worktree }),
    command: (command) => api.postMessage({ type: 'host', command }),
  };

  return (
    <main data-view="panel" className={narrow ? 'narrow' : undefined}>
      {notice ? (
        <p className="notice" role="alert">
          {notice}
        </p>
      ) : null}
      {!snapshot ? (
        <p className="page">Loading…</p>
      ) : 'failure' in snapshot ? (
        <Failure route={snapshot.route} text={snapshot.failure} host={host} />
      ) : (
        <ActionOutcomes.Provider value={outcomes}>
          <ActionResults.Provider value={results}>
          <CIMemory.Provider value={{ memo: ciMemo.current, changed: ciChanged }}>
          <Pickers.Provider value={{ lists, ask }}>
            <Files.Provider value={files}>
              <Drafts.Provider value={draftsOf}>
                <Screen
                  route={snapshot.route}
                  envelope={snapshot.envelope}
                  connection={snapshot.connection}
                  folders={snapshot.folders}
                  navigation={snapshot.navigation}
                  opened={opened.current}
                  onOpened={(n) => {
                    opened.current = n;
                    keep();
                  }}
                  send={send}
                  host={host}
                  narrow={narrow}
                />
              </Drafts.Provider>
            </Files.Provider>
          </Pickers.Provider>
          </CIMemory.Provider>
          </ActionResults.Provider>
        </ActionOutcomes.Provider>
      )}
    </main>
  );
}

export function errorText(env: Envelope): string {
  if (!env.error) {
    return '';
  }
  return env.error.next ? `${env.error.message} Next: ${env.error.next}` : env.error.message;
}

/** A screen whose read failed: why, and a way back. */
function Failure({ route, text, host }: { route: Route; text: string; host: Host }) {
  return (
    <section className="error">
      <header className="page-header">
        <h1>{title(route)}</h1>
      </header>
      <div className="page">
        <p role="alert">{text}</p>
        {route.screen !== 'home' ? (
          <p>
            <button onClick={() => host.navigate({ screen: 'home' })}>Go to Home</button>
          </p>
        ) : null}
      </div>
    </section>
  );
}

function Screen(props: {
  route: Route;
  envelope: Envelope;
  connection?: Connection;
  folders?: string[];
  navigation?: number;
  opened?: number;
  onOpened: (navigation: number) => void;
  send: Send;
  host: Host;
  narrow: boolean;
}) {
  const { route, envelope, send, host, narrow } = props;
  if (envelope.error) {
    return <Failure route={route} text={errorText(envelope)} host={host} />;
  }
  switch (route.screen) {
    case 'home':
      return <Home view={envelope.result as HomeView} send={send} navigate={host.navigate} openProject={host.openProject} />;
    case 'start':
      return <StartRun key={`${route.workflow ?? ''}:${JSON.stringify(route.values ?? {})}`} view={envelope.result as HomeView} route={route} folders={props.folders ?? []} send={send} navigate={host.navigate} />;
    case 'settings':
      if (route.view === 'setup') {
        // Opened at a question (J5.7), it is built again for another one.
        return <SetupScreen key={route.question ?? ''} view={envelope.result as SetupView} send={send} host={host} question={route.question} />;
      }
      return <Settings view={envelope.result as ConfigView} send={send} host={host} connection={props.connection} />;
    case 'run': {
      const view = envelope.result as RunView;
      // Opened on its Add a check form (issue 198), it opens anew on each
      // navigation that asks for it, and not on a refresh or a reload of
      // the same one.
      const form = route.form ? `${route.form}:${props.navigation ?? 0}` : '';
      // The navigation counts as opened once a Run screen is built on its
      // form, not when its snapshot comes: one that failed, or that a later
      // snapshot replaced before it was drawn, leaves the form to open.
      const { navigation } = props;
      const open = route.form !== undefined && (navigation === undefined || navigation !== props.opened);
      return (
        <Run
          key={`${view.run_id}:${form}`}
          view={view}
          send={send}
          host={host}
          narrow={narrow}
          form={open ? route.form : undefined}
          onOpened={navigation === undefined ? undefined : () => props.onOpened(navigation)}
        />
      );
    }
    case 'journeys': {
      if (route.runId !== undefined) {
        const view = envelope.result as RunView;
        if (view.workflow === 'approve-contracts') {
          return <JourneyReview key={view.run_id} view={view} send={send} host={host} />;
        }
        return <JourneyBuilder key={view.run_id} view={view} send={send} host={host} />;
      }
      return <JourneysScreen view={envelope.result as HomeView} send={send} host={host} />;
    }
    case 'contracts': {
      if (route.runId !== undefined) {
        const view = envelope.result as RunView;
        return <ContractsReview key={view.run_id} view={view} send={send} host={host} />;
      }
      return <ContractsScreen view={envelope.result as ContractsView} send={send} host={host} />;
    }
  }
}

/** A screen's title, for one whose read failed. */
function title(route: Route): string {
  switch (route.screen) {
    case 'home':
      return 'Home';
    case 'start':
      return 'Start a run';
    case 'settings':
      return 'Settings';
    case 'run':
      return `Run ${route.runId}`;
    case 'journeys':
      return route.runId === undefined ? 'Journeys' : `Journeys: run ${route.runId}`;
    case 'contracts':
      return route.runId === undefined ? 'Contracts' : `Contracts: run ${route.runId}`;
  }
}
