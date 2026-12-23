// Journeys (ADR-017): the Journeys screen, and the Journey builder (J9). The
// screen shows the journeys of the profile's user_journey document (J9.6):
// the list, the selected journey's drawing on the journey builder's canvas,
// read-only, the selected step's details and the issues and pull requests
// that cite it, open ones first and the closed and merged ones collapsed;
// and the document's approval, with what it means and the main action Go
// chose (J9.7). Review and approve starts an approve-journeys run, whose
// contracts gate then shows here in place (JourneyReview). The builder shows
// a journey-builder run's question beside the journey graph, as `prodcaptain
// status <run> --json --graph` gives them after each answer (J9.2, J9.3);
// its question's buttons send only the answer action Go allows (J9.4,
// J9.5). After Done it shows the contracts gate, then the docs pull request
// (J9.5).
import { useMemo, useRef, useState } from 'react';
import { Controls, Handle, Position, ReactFlow } from '@xyflow/react';
import type { Node, NodeProps } from '@xyflow/react';
import { FormPanel, FormPark } from './Form';
import { place } from './layout';
import { NextStepBar, StatusPill, usePending } from './parts';
import { ParkPanel, PullRequest, RunControls } from './Run';
import type { Send } from './parts';
import type { Host } from './App';
import type { Citation, HomeJourneys, HomeView, Journey, JourneyGraph, JourneyStep, NextStep, Route, RunView } from './protocol';

/** Shows another screen of the panel. */
export type Navigate = (route: Route) => void;

/** The reserved option that ends the questions, which the builder offers as its Done button. */
const DONE = 'Done';

/** The approval states, in words. */
const APPROVAL: Record<string, string> = {
  approved: 'Approved',
  changed: 'Changed since its approval',
  not_approved: 'Not approved',
  unknown: 'Approval unknown',
};

/** The Journeys screen: the approval and its next action, the journeys, a journey's drawing and a step's details. */
export function JourneysScreen({ view, send: post, host }: { view: HomeView; send: Send; host: Host }) {
  const navigate = host.navigate;
  const journeys = view.journeys;
  const builder = journeys.builder;
  const start = view.workflows.find((w) => w.name === 'journey-builder');
  const [pending, send] = usePending(post);
  return (
    <div className="journeys-screen">
      <header className="page-header">
        <div>
          <h1>Journeys</h1>
          <p className="subtitle">The user journeys your contract promises, and the issues and pull requests that cite them.</p>
        </div>
        <div className="journeys-actions">
          {journeys.document ? (
            <button className="open-document" onClick={() => host.command('open-journeys-document')}>
              Open document
            </button>
          ) : null}
          {builder ? (
            <button className="open-builder" onClick={() => navigate({ screen: 'journeys', runId: builder.run_id })}>
              Open the journey builder
            </button>
          ) : start ? (
            <span className="build-journeys">
              <button className="start-builder" onClick={() => navigate({ screen: 'start', workflow: start.name })}>
                Build journeys
              </button>
              <span className="quiet">Write or rewrite the journeys by answering questions, one at a time.</span>
            </span>
          ) : null}
        </div>
      </header>
      {journeys.approval ? <ApprovalBar journeys={journeys} pending={pending} send={send} navigate={navigate} /> : null}
      <div className="page">
        {view.journey_drift ? (
          <section className="card setup-problem drift" role="status">
            <h3>{view.journey_drift.headline}</h3>
            <p className="quiet">{view.journey_drift.line}</p>
          </section>
        ) : null}
        <JourneysPart journeys={journeys} canBuild={!!start || !!builder} />
      </div>
    </div>
  );
}

/**
 * The document's approval: its state, the sentence Go wrote for it, and the
 * one main action Go chose. Review and approve starts an approve-journeys
 * run, which then opens here; a run already waiting at a gate opens on the
 * screen Go names. Amber only when it is the operator's turn: a main action.
 */
function ApprovalBar({ journeys, pending, send, navigate }: { journeys: HomeJourneys; pending: boolean; send: Send; navigate: Navigate }) {
  const approval = journeys.approval!;
  const main = approval.main;
  const next: NextStep = {
    headline: `${journeys.document ?? 'The journeys document'}: ${APPROVAL[approval.state] ?? approval.state}`,
    line: approval.line ?? approval.problem ?? '',
    tone: main ? 'attention' : approval.state === 'approved' ? 'done' : 'stopped',
    ...(main ? { main: { id: main.id, label: main.label, short: main.label } } : {}),
  };
  const onMain = () => {
    if (main?.argv) {
      send(main.argv);
    } else if (main?.run_id) {
      navigate({ screen: main.screen === 'journeys' ? 'journeys' : 'run', runId: main.run_id });
    }
  };
  return (
    <div className={`journeys-approval approval-${approval.state}`} data-approval={approval.state}>
      <NextStepBar next={next} onMain={onMain} mainDisabled={pending && !!main?.argv} />
    </div>
  );
}

/**
 * The journeys of the user_journey document: the list, the selected
 * journey's drawing and steps, and the selected step's details. Each state
 * the screen can't draw says what is wrong and what to do.
 */
export function JourneysPart({ journeys, canBuild }: { journeys: HomeJourneys; canBuild: boolean }) {
  const [picked, setPicked] = useState<string>();
  const [step, setStep] = useState<string>();
  const journey = journeys.list.find((j) => j.id === picked) ?? journeys.list[0];
  const selected = journey?.steps.find((s) => s.id === step);
  const choose = (id: string) => {
    setPicked(id);
    setStep(undefined);
  };
  const fix = canBuild ? ' Fix the document, or build the journeys with Build journeys.' : ' Fix the document.';
  return (
    <section className="section journeys">
      {journeys.problem ? (
        <p className="journeys-problem" role="alert">
          {journeys.list.length > 0 ? 'The document was read only in part: ' : ''}
          {journeys.problem}.{journeys.list.length > 0 ? ' The journeys before the problem are shown.' : ''}
          {fix}
        </p>
      ) : journeys.list.length === 0 && journeys.document ? (
        <p className="journeys-empty">
          {journeys.document} has no journeys: no <code>## J&lt;n&gt; — &lt;title&gt;</code> section.{fix}
        </p>
      ) : null}
      {journeys.citations_problem ? (
        <p className="citations-problem" role="status">
          {journeys.citations_problem}
        </p>
      ) : null}
      {journey ? (
        <div className="journeys-body">
          <nav className="journey-list" aria-label="Journeys">
            <h2>User journeys</h2>
            <ul>
              {journeys.list.map((j) => (
                <li key={j.id} data-journey={j.id}>
                  <button className={j.id === journey.id ? 'journey-item selected' : 'journey-item'} aria-pressed={j.id === journey.id} onClick={() => choose(j.id)}>
                    <strong>{j.id}</strong> <span className="journey-title">{j.title}</span>
                    <span className="quiet journey-count">{steps(j.steps.length)}</span>
                  </button>
                </li>
              ))}
            </ul>
          </nav>
          <div className="journey-drawing">
            <h2>
              {journey.id} — {journey.title}
            </h2>
            {journey.steps.length === 0 ? (
              <p className="journey-canvas empty no-steps">
                {journey.id} has no steps: its section has no step table. Add one, with a row per step (| {journey.id}.1 | … |), to {journeys.document ?? 'the document'}.
              </p>
            ) : (
              <JourneyCanvas key={journey.id} graph={journey.graph} selected={selected?.id} onSelect={setStep} />
            )}
          </div>
          <aside className="journey-details" aria-label="Details">
            {selected ? (
              <StepDetails step={selected} onBack={() => setStep(undefined)} uncited={!journeys.citations_problem} />
            ) : (
              <JourneyDetails journey={journey} onPick={setStep} uncited={!journeys.citations_problem} />
            )}
          </aside>
        </div>
      ) : null}
    </section>
  );
}

function steps(n: number): string {
  return n === 1 ? '1 step' : `${n} steps`;
}

/** A journey with no step picked: every step's text, each one a way to its details, and what cites the journey. */
function JourneyDetails({ journey, onPick, uncited }: { journey: Journey; onPick: (step: string) => void; uncited: boolean }) {
  return (
    <div className="journey-steps" data-journey-details={journey.id}>
      <h3>Steps</h3>
      {journey.steps.length > 0 ? (
        <ol className="step-list">
          {journey.steps.map((s) => (
            <li key={s.id} data-step={s.id}>
              <button className="step-item" onClick={() => onPick(s.id)}>
                <strong>{s.id}</strong> {s.step}
              </button>
            </li>
          ))}
        </ol>
      ) : (
        <p className="quiet">No steps.</p>
      )}
      <Citations list={journey.cited_by} what={journey.id} uncited={uncited} />
    </div>
  );
}

/** A picked step: its ID, text and priority, its success condition and edge states where the document has them, and what cites it. */
function StepDetails({ step, onBack, uncited }: { step: JourneyStep; onBack: () => void; uncited: boolean }) {
  return (
    <div className="step-details" data-step-details={step.id}>
      <button className="back-to-journey" onClick={onBack}>
        All steps
      </button>
      <h3>
        {step.id} <span className="step-text">{step.step}</span>
      </h3>
      <dl>
        {step.priority ? (
          <>
            <dt>Priority</dt>
            <dd className="step-priority">{step.priority}</dd>
          </>
        ) : null}
        {step.success ? (
          <>
            <dt>Success condition</dt>
            <dd className="step-success">{step.success}</dd>
          </>
        ) : null}
        {step.edge_states ? (
          <>
            <dt>Trust and edge states</dt>
            <dd className="step-edge">{step.edge_states}</dd>
          </>
        ) : null}
      </dl>
      <Citations list={step.cited_by} what={step.id} uncited={uncited} />
    </div>
  );
}

/**
 * The issues and pull requests that cite a journey or step, as Go ordered
 * them: open ones listed, closed and merged ones collapsed under a count.
 * Only a read that succeeded can tell that nothing cites it.
 */
function Citations({ list, what, uncited }: { list: Citation[]; what: string; uncited: boolean }) {
  const open = list.filter((c) => c.state === 'open');
  const done = list.filter((c) => c.state !== 'open');
  return (
    <div className="citations">
      <h4>Cited by</h4>
      {list.length === 0 ? uncited ? <p className="uncited quiet">No issue or pull request cites {what}.</p> : null : null}
      {open.length > 0 ? <CitationList list={open} /> : null}
      {done.length > 0 ? (
        <details className="closed-citations">
          <summary>{done.length} closed or merged</summary>
          <CitationList list={done} />
        </details>
      ) : null}
    </div>
  );
}

function CitationList({ list }: { list: Citation[] }) {
  return (
    <ul className="citation-list">
      {list.map((c) => (
        <li key={`${c.kind}-${c.number}`} data-citation={c.number}>
          <a href={c.url}>
            #{c.number} {c.title}
          </a>{' '}
          <span className="citation-kind quiet">
            ({c.kind === 'pr' ? 'pull request' : 'issue'}, {c.state}) cites {c.ids.join(', ')}
          </span>
        </li>
      ))}
    </ul>
  );
}

/**
 * An approve-journeys run on the Journeys screen (J9.7): its contracts gate
 * in place, with the journeys document alone, its diff and Approve; once it
 * passed, that the document is approved. The run's controls are above, as on
 * its own screen.
 */
export function JourneyReview({ view, send: post, host }: { view: RunView; send: Send; host: Host }) {
  const [pending, send] = usePending(post);
  const side = useRef<HTMLDivElement>(null);
  const gate = view.park?.kind === 'approval' && view.gate !== undefined;
  const parked = view.graph.nodes.find((n) => n.id === view.park?.step);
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
    <div className="journey-review-screen">
      <header className="run-header">
        <div className="run-title">
          <h1>Review the journeys</h1>
          <StatusPill status={view.display_status} />
        </div>
        <RunControls view={view} pending={pending} send={send} />
      </header>
      <NextStepBar next={view.next_step} onMain={onMain} mainDisabled={pending && !!mainAction} />
      <div className="page journey-review" ref={side} tabIndex={-1}>
        {gate ? (
          <ParkPanel view={view} main={parked?.main} pending={pending} send={send} host={host} />
        ) : (
          <p className="review-state">
            {view.status === 'completed'
              ? 'Approved: the journeys document is approved at this revision.'
              : `The review is ${view.status}${view.reason ? `: ${view.reason}` : '.'}`}
          </p>
        )}
        <p>
          <button className="back-to-journeys" onClick={() => host.navigate({ screen: 'journeys' })}>
            Back to the journeys
          </button>{' '}
          <button className="open-run" onClick={() => host.navigate({ screen: 'run', runId: view.run_id })}>
            Open the run
          </button>
        </p>
      </div>
    </div>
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

type JourneyNode = Node<{ node: JourneyGraph['nodes'][number]; selected: boolean; onSelect?: (step: string) => void }, 'journey'>;
const NODE_TYPES = { journey: JourneyBox };

/**
 * The journey graph, as Go drew it: placed, never changed. With onSelect,
 * each step is a button that picks it, so the drawing works with the
 * keyboard; the picked one is marked.
 */
function JourneyCanvas({ graph, selected, onSelect }: { graph?: JourneyGraph; selected?: string; onSelect?: (step: string) => void }) {
  const shape = JSON.stringify(graph ? [graph.nodes.map((n) => n.id), graph.edges] : []);
  const boxes = useMemo(() => place(graph ?? { nodes: [], edges: [] }), [shape]);
  if (!graph || graph.nodes.length === 0) {
    return <p className="journey-canvas empty">Nothing drafted yet: the graph shows each answer once it is given.</p>;
  }
  const nodes = graph.nodes.map((n): JourneyNode => {
    const { x, y, width, height } = boxes.get(n.id)!;
    return { id: n.id, type: 'journey', position: { x, y }, width, height, data: { node: n, selected: !!n.step && n.step === selected, onSelect } };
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
        nodesFocusable={false}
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
function JourneyBox({ data: { node, selected, onSelect } }: NodeProps<JourneyNode>) {
  const body = (
    <>
      <span className="journey-kind">{node.kind}</span>
      <span className="journey-label">{node.label}</span>
    </>
  );
  const step = node.step;
  return (
    <div className={`journey-node kind-${node.kind}${selected ? ' selected' : ''}`} data-node={node.id} title={node.label}>
      <Handle type="target" position={Position.Top} isConnectable={false} />
      {onSelect && step ? (
        <button className="journey-pick" data-step={step} aria-pressed={selected} onClick={() => onSelect(step)}>
          {body}
        </button>
      ) : (
        body
      )}
      <Handle type="source" position={Position.Bottom} isConnectable={false} />
    </div>
  );
}
