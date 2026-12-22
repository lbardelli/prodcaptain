// The webview's root: it asks the shim for a snapshot when it loads (it
// reloads each time it becomes visible, as retainContextWhenHidden is off),
// draws the screen the snapshot is for, and sends navigation and actions back.
// The route it keeps is the serializer's state; everything else is the
// latest snapshot's.
import { useEffect, useRef, useState } from 'react';
import { Config } from './Config';
import { Home, WorkflowCard } from './Home';
import { JourneyBuilder, JourneysPart, Navigate } from './Journeys';
import { Run } from './Run';
import type { ConfigView, Envelope, HomeView, PanelMessage, Picked, Route, RunView, VsCodeApi } from './protocol';
import { ActionOutcomes, PickerList, Pickers, Send } from './parts';

const SCREENS: { screen: Route['screen']; title: string }[] = [
  { screen: 'home', title: 'Home' },
  { screen: 'config', title: 'Config' },
  { screen: 'journeys', title: 'Journeys' },
];

/** What the screen draws: the latest snapshot, or why the latest read failed. */
type Shown = { route: Route; envelope: Envelope } | { route: Route; failure: string };

/**
 * Where a mount's action ids start: at random, as the webview loads again
 * each time it is shown while an action it sent may still be running, so an
 * id from an earlier load is not given again. It stays below 2^52, leaving
 * room under Number.MAX_SAFE_INTEGER, the largest id the router takes.
 */
function firstId(): number {
  const [high, low] = crypto.getRandomValues(new Uint32Array(2));
  return (high & 0xfffff) * 2 ** 32 + low;
}

export function App({ api }: { api: VsCodeApi }) {
  const [snapshot, setSnapshot] = useState<Shown>();
  const [notice, setNotice] = useState('');
  // Each answered action's outcome, by the id the webview gave it.
  const [outcomes, setOutcomes] = useState<ReadonlyMap<number, boolean>>(new Map());
  const [lists, setLists] = useState<ReadonlyMap<string, PickerList>>(new Map());
  const [start] = useState(firstId);
  const lastId = useRef(start);

  useEffect(() => {
    const onMessage = (e: MessageEvent<PanelMessage>) => {
      const m = e.data;
      switch (m.type) {
        case 'snapshot':
          api.setState({ route: m.route });
          setSnapshot({ route: m.route, envelope: m.envelope });
          break;
        case 'snapshot-failed':
          // Nothing of an earlier snapshot stays drawn: its actions may no
          // longer be allowed. The route is kept all the same, as the shim
          // keeps it, so a restored panel reads it again.
          api.setState({ route: m.route });
          setSnapshot({ route: m.route, failure: m.message });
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
          break;
        case 'refused':
        case 'failed':
          setNotice(m.message);
          answered(m.id, false);
          break;
      }
    };
    // An outcome without an id answers no action the webview can tell.
    const answered = (id: number | undefined, ok: boolean) => {
      if (id !== undefined) {
        setOutcomes((o) => new Map(o).set(id, ok));
      }
    };
    const listed = (kind: string, list: PickerList) => setLists((l) => new Map(l).set(kind, list));
    window.addEventListener('message', onMessage);
    api.postMessage({ type: 'ready' });
    return () => window.removeEventListener('message', onMessage);
  }, [api]);

  const send: Send = (argv, params) => {
    const id = ++lastId.current;
    api.postMessage(params ? { type: 'action', argv, params, id } : { type: 'action', argv, id });
    return id;
  };
  const ask = (kind: string) => {
    setLists((l) => new Map(l).set(kind, 'reading'));
    api.postMessage({ type: 'pick', kind });
  };
  const navigate: Navigate = (route) => api.postMessage({ type: 'navigate', route });
  const route = snapshot?.route;

  return (
    <>
      <nav>
        {SCREENS.map((s) => (
          <button
            key={s.screen}
            aria-current={route?.screen === s.screen ? 'page' : undefined}
            onClick={() => navigate({ screen: s.screen })}
          >
            {s.title}
          </button>
        ))}
      </nav>
      {notice ? (
        <p className="notice" role="alert">
          {notice}
        </p>
      ) : null}
      {!snapshot ? (
        <p>Loading…</p>
      ) : 'failure' in snapshot ? (
        <section className="error">
          <h1>{title(snapshot.route)}</h1>
          <p role="alert">{snapshot.failure}</p>
        </section>
      ) : (
        <ActionOutcomes.Provider value={outcomes}>
          <Pickers.Provider value={{ lists, ask }}>
            <Screen route={snapshot.route} envelope={snapshot.envelope} send={send} navigate={navigate} />
          </Pickers.Provider>
        </ActionOutcomes.Provider>
      )}
    </>
  );
}

function errorText(env: Envelope): string {
  if (!env.error) {
    return '';
  }
  return env.error.next ? `${env.error.message} Next: ${env.error.next}` : env.error.message;
}

function Screen({ route, envelope, send, navigate }: { route: Route; envelope: Envelope; send: Send; navigate: Navigate }) {
  if (envelope.error) {
    return (
      <section className="error">
        <h1>{title(route)}</h1>
        <p role="alert">{errorText(envelope)}</p>
      </section>
    );
  }
  switch (route.screen) {
    case 'home':
      return (
        <>
          <h1>Home</h1>
          <Home view={envelope.result as HomeView} send={send} navigate={navigate} />
        </>
      );
    case 'config':
      return (
        <>
          <h1>Config</h1>
          <Config view={envelope.result as ConfigView} send={send} />
        </>
      );
    case 'run': {
      const view = envelope.result as RunView;
      return (
        <>
          <h1>
            {view.workflow} <small>{title(route)}</small>
          </h1>
          {view.journeys ? (
            <button className="open-builder" onClick={() => navigate({ screen: 'journeys', runId: view.run_id })}>
              Open the journey builder
            </button>
          ) : null}
          <Run key={view.run_id} view={view} send={send} />
        </>
      );
    }
    case 'journeys': {
      if (route.runId !== undefined) {
        const view = envelope.result as RunView;
        return (
          <>
            <h1>{title(route)}</h1>
            <JourneyBuilder key={view.run_id} view={view} send={send} navigate={navigate} />
          </>
        );
      }
      // The journeys, and the card that starts the journey builder.
      const view = envelope.result as HomeView;
      const builder = view.workflows.find((w) => w.name === 'journey-builder');
      return (
        <>
          <h1>{title(route)}</h1>
          <JourneysPart journeys={view.journeys} navigate={navigate} />
          {builder ? <WorkflowCard workflow={builder} send={send} /> : null}
        </>
      );
    }
  }
}

function title(route: Route): string {
  if (route.screen === 'run') {
    return `Run ${route.runId}`;
  }
  if (route.screen === 'journeys' && route.runId !== undefined) {
    return `Journey builder ${route.runId}`;
  }
  return SCREENS.find((s) => s.screen === route.screen)?.title ?? route.screen;
}
