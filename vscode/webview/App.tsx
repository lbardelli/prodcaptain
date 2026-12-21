// The webview's root: it asks the shim for a snapshot when it loads (it
// reloads each time it becomes visible, as retainContextWhenHidden is off),
// draws the screen the snapshot is for, and sends navigation and actions back.
// The route it keeps is the serializer's state; everything else is the
// latest snapshot's.
import { useEffect, useState } from 'react';
import { Config } from './Config';
import { Home } from './Home';
import type { ConfigView, Envelope, HomeView, PanelMessage, Route, VsCodeApi } from './protocol';
import { ActionOutcome, Outcome, Send } from './parts';

const SCREENS: { screen: Route['screen']; title: string }[] = [
  { screen: 'home', title: 'Home' },
  { screen: 'config', title: 'Config' },
  { screen: 'journeys', title: 'Journeys' },
];

/** What the screen draws: the latest snapshot, or why the latest read failed. */
type Shown = { route: Route; envelope: Envelope } | { route: Route; failure: string };

export function App({ api }: { api: VsCodeApi }) {
  const [snapshot, setSnapshot] = useState<Shown>();
  const [notice, setNotice] = useState('');
  const [outcome, setOutcome] = useState<Outcome>({ seq: 0, ok: false });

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
        case 'result':
          setNotice(m.envelope.error ? errorText(m.envelope) : '');
          setOutcome((o) => ({ seq: o.seq + 1, ok: !m.envelope.error }));
          break;
        case 'refused':
        case 'failed':
          setNotice(m.message);
          setOutcome((o) => ({ seq: o.seq + 1, ok: false }));
          break;
      }
    };
    window.addEventListener('message', onMessage);
    api.postMessage({ type: 'ready' });
    return () => window.removeEventListener('message', onMessage);
  }, [api]);

  const send: Send = (argv, params) => api.postMessage(params ? { type: 'action', argv, params } : { type: 'action', argv });
  const route = snapshot?.route;

  return (
    <>
      <nav>
        {SCREENS.map((s) => (
          <button
            key={s.screen}
            aria-current={route?.screen === s.screen ? 'page' : undefined}
            onClick={() => api.postMessage({ type: 'navigate', route: { screen: s.screen } })}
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
        <ActionOutcome.Provider value={outcome}>
          <Screen route={snapshot.route} envelope={snapshot.envelope} send={send} />
        </ActionOutcome.Provider>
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

function Screen({ route, envelope, send }: { route: Route; envelope: Envelope; send: Send }) {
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
          <Home view={envelope.result as HomeView} send={send} />
        </>
      );
    case 'config':
      return (
        <>
          <h1>Config</h1>
          <Config view={envelope.result as ConfigView} send={send} />
        </>
      );
    default:
      // The run canvas and the journey builder come later; until then the
      // snapshot is shown as it is.
      return (
        <>
          <h1>{title(route)}</h1>
          <pre>{JSON.stringify(envelope.result ?? null, null, 2)}</pre>
        </>
      );
  }
}

function title(route: Route): string {
  return route.screen === 'run' ? `Run ${route.runId}` : SCREENS.find((s) => s.screen === route.screen)?.title ?? route.screen;
}
