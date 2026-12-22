// Journeys (ADR-017): the Journeys screen, and the Journey builder (J9). The
// screen shows the journeys of the profile's user_journey document,
// the issues and pull requests that cite each, and the document's approval,
// as `prodcaptain home --json` gives them. The builder shows a journey-builder
// run's question beside the journey graph, as `prodcaptain status <run> --json
// --graph` gives them after each answer (J9.2, J9.3); its question's buttons
// send only the answer action Go allows (J9.4, J9.5). After Done it shows the
// contracts gate, then the docs pull request (J9.5).
import { useMemo, useRef } from 'react';
import { Controls, Handle, Position, ReactFlow } from '@xyflow/react';
import type { Node, NodeProps } from '@xyflow/react';
import { FormPanel, FormPark } from './Form';
import { place } from './layout';
import { NextStepBar, StatusPill, usePending } from './parts';
import { ParkPanel, PullRequest, RunControls } from './Run';
import type { Send } from './parts';
import type { Host } from './App';
import type { HomeJourneys, HomeView, JourneyGraph, Route, RunView } from './protocol';

/** Shows another screen of the panel. */
export type Navigate = (route: Route) => void;

/** The reserved option that ends the questions, which the builder offers as its Done button. */
const DONE = 'Done';

const APPROVAL: Record<string, string> = {
  approved: 'Approved at the contracts gate',
  changed: 'Changed since its approval: not approved at this revision',
  not_approved: 'Not approved',
  unknown: 'Approval unknown',
};

/** The Journeys screen: the journeys, what cites them, and the builder. */
export function JourneysScreen({ view, navigate }: { view: HomeView; navigate: Navigate }) {
  const builder = view.journeys.builder;
  const start = view.workflows.find((w) => w.name === 'journey-builder');
  return (
    <div className="journeys-screen">
      <header className="page-header">
        <div>
          <h1>Journeys</h1>
          <p className="subtitle">The user journeys your contract promises, and the issues and pull requests that cite them.</p>
        </div>
        {builder ? (
          <button className="primary open-builder" onClick={() => navigate({ screen: 'journeys', runId: builder.run_id })}>
            Open the journey builder
          </button>
        ) : start ? (
          <button className="primary start-builder" onClick={() => navigate({ screen: 'start', workflow: start.name })}>
            Build journeys
          </button>
        ) : null}
      </header>
      <div className="page">
        {view.journey_drift ? (
          <section className="card setup-problem drift" role="status">
            <h3>{view.journey_drift.headline}</h3>
            <p className="quiet">{view.journey_drift.line}</p>
          </section>
        ) : null}
        <JourneysPart journeys={view.journeys} navigate={navigate} />
      </div>
    </div>
  );
}

/** The journeys of the user_journey document, with their citations and approval. */
export function JourneysPart({ journeys, navigate }: { journeys: HomeJourneys; navigate: Navigate }) {
  const { approval, builder } = journeys;
  return (
    <section className="section journeys">
      <h2>User journeys</h2>
      {journeys.document ? (
        <p className="journeys-document">
          <code>{journeys.document}</code>
          {approval ? (
            <>
              {' '}
              — <span className={`approval approval-${approval.state}`}>{APPROVAL[approval.state] ?? approval.state}</span>
              {approval.problem ? `: ${approval.problem}` : ''}
            </>
          ) : null}
        </p>
      ) : null}
      {journeys.problem ? <p className="journeys-problem">{journeys.problem}</p> : null}
      {builder ? (
        <p className="journeys-builder">
          The journey builder is {builder.status}.{' '}
          <button className="open-builder" onClick={() => navigate({ screen: 'journeys', runId: builder.run_id })}>
            Open the journey builder
          </button>
        </p>
      ) : null}
      {journeys.citations_problem ? <p className="citations-problem">{journeys.citations_problem}</p> : null}
      {journeys.list.length > 0 ? (
        <ul className="journey-list">
          {journeys.list.map((j) => (
            <li key={j.id} data-journey={j.id}>
              <strong>
                {j.id} — {j.title}
              </strong>
              <span className="journey-steps"> ({j.steps.map((s) => s.id).join(', ') || 'no steps'})</span>
              {j.cited_by.length > 0 ? (
                <ul className="citations">
                  {j.cited_by.map((c) => (
                    <li key={c.number} data-citation={c.number}>
                      <a href={c.url}>
                        #{c.number} {c.title}
                      </a>{' '}
                      <span className="citation-kind">
                        ({c.kind === 'pr' ? 'pull request' : 'issue'}, {c.state})
                      </span>{' '}
                      cites {c.ids.join(', ')}
                    </li>
                  ))}
                </ul>
              ) : journeys.citations_problem ? null : (
                // Only a read that succeeded can tell that nothing cites it.
                <p className="uncited">No issue or pull request cites it.</p>
              )}
            </li>
          ))}
        </ul>
      ) : null}
    </section>
  );
}

/**
 * The Journey builder screen: the question the run waits at beside the
 * journey graph. After Done, the contracts gate's documents and diff, with
 * Approve; once the run is over, the pull request it opened and what is left
 * to do. Otherwise it says what the run is doing and why. The run's
 * controls are below, Abandon asking first, as on the run's own screen.
 */
export function JourneyBuilder({ view, send: post, host }: { view: RunView; send: Send; host: Host }) {
  const [pending, send] = usePending(post);
  const navigate = host.navigate;
  const answer = view.allowed.find((a) => a.id === 'answer');
  const form = view.park?.kind === 'form' && answer && view.park.data ? (view.park.data as FormPark) : undefined;
  const gate = view.park?.kind === 'approval' && view.gate !== undefined;
  const parked = view.graph.nodes.find((n) => n.id === view.park?.step);
  const { pr, handoff } = view.summary ?? {};
  // The main action Go chose: an allowed action runs; a place (the question,
  // the gate or the output) is this screen's question side, which shows it.
  const side = useRef<HTMLDivElement>(null);
  const main = view.next_step.main;
  const mainAction = main ? view.allowed.find((a) => a.id === main.id) : undefined;
  const onMain = () => {
    if (mainAction) {
      send(mainAction.argv);
    } else if (main) {
      side.current?.scrollIntoView?.({ block: 'nearest' });
      side.current?.focus();
    }
  };
  return (
    <div className="journey-builder-screen">
      <header className="run-header">
        <div className="run-title">
          <h1>Journey builder</h1>
          <StatusPill status={view.display_status} />
        </div>
        <RunControls view={view} pending={pending} send={send} />
      </header>
      <NextStepBar next={view.next_step} onMain={onMain} mainDisabled={pending && !!mainAction} />
      <div className="journey-builder">
      <div className="builder-side">
        <div className="builder-question" ref={side} tabIndex={-1}>
          {form && answer ? (
            // A new question starts with an empty answer.
            <FormPanel key={form.n} form={form} answer={answer} pending={pending} send={send} done={DONE} />
          ) : gate ? (
            <ParkPanel view={view} main={parked?.main} pending={pending} send={send} host={host} />
          ) : (
            <p className="builder-waiting">
              The run is <span className="run-status">{view.status}</span>
              {view.step ? ` at ${view.step}` : ''}: there is no question to answer now.
              {view.park?.reason || view.reason ? ` ${view.park?.reason ?? view.reason}` : ''}
            </p>
          )}
          {pr ? <PullRequest pr={pr} /> : null}
          {handoff?.operator_actions?.length ? (
            <ul className="builder-todo">
              {handoff.operator_actions.map((s, i) => (
                <li key={i}>{s}</li>
              ))}
            </ul>
          ) : null}
          <button className="open-run" onClick={() => navigate({ screen: 'run', runId: view.run_id })}>
            Open the run
          </button>
        </div>
      </div>
      <JourneyCanvas graph={view.journeys} />
      </div>
    </div>
  );
}

type JourneyNode = Node<{ node: JourneyGraph['nodes'][number] }, 'journey'>;
const NODE_TYPES = { journey: JourneyBox };

/** The journey graph, as Go drew it from the draft: placed, never changed. */
function JourneyCanvas({ graph }: { graph?: JourneyGraph }) {
  const shape = JSON.stringify(graph ? [graph.nodes.map((n) => n.id), graph.edges] : []);
  const boxes = useMemo(() => place(graph ?? { nodes: [], edges: [] }), [shape]);
  if (!graph || graph.nodes.length === 0) {
    return <p className="journey-canvas empty">Nothing drafted yet: the graph shows each answer once it is given.</p>;
  }
  const nodes = graph.nodes.map((n): JourneyNode => {
    const { x, y, width, height } = boxes.get(n.id)!;
    return { id: n.id, type: 'journey', position: { x, y }, width, height, data: { node: n } };
  });
  const edges = graph.edges.map((e) => ({ id: `${e.from} ${e.to}`, source: e.from, target: e.to, focusable: false }));
  return (
    <div className="journey-canvas canvas">
      <ReactFlow
        nodes={nodes}
        edges={edges}
        nodeTypes={NODE_TYPES}
        nodesDraggable={false}
        nodesConnectable={false}
        elementsSelectable={false}
        deleteKeyCode={null}
        minZoom={0.05}
        maxZoom={1.5}
        fitView
      >
        <Controls showInteractive={false} />
      </ReactFlow>
    </div>
  );
}

/** One node of the journey graph: a persona, a journey, or a journey's trigger, step, decision, failure or success. */
function JourneyBox({ data: { node } }: NodeProps<JourneyNode>) {
  return (
    <div className={`journey-node kind-${node.kind}`} data-node={node.id} title={node.label}>
      <Handle type="target" position={Position.Top} isConnectable={false} />
      <span className="journey-kind">{node.kind}</span>
      <span className="journey-label">{node.label}</span>
      <Handle type="source" position={Position.Bottom} isConnectable={false} />
    </div>
  );
}
