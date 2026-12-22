// Run: the canvas of a run's workflow, its top bar, the panel of the node
// picked on it, and the run's variables, all as `prodcaptain status <run> --json
// --graph` gives them. Go computes the graph, each node's state and the
// actions the run allows now; this places and draws them, and enables exactly
// those actions (J5.1, P22).
import { useMemo, useState } from 'react';
import { Controls, Handle, MiniMap, Position, ReactFlow } from '@xyflow/react';
import type { Node, NodeChange, NodeProps } from '@xyflow/react';
import { place } from './layout';
import { ParamsForm, Send, usePending } from './parts';
import type { Action, GraphNode, RunView } from './protocol';

export function Run({ view, send: post }: { view: RunView; send: Send }) {
  const [selected, setSelected] = useState<string>();
  const [pending, send] = usePending(post);
  const node = view.graph.nodes.find((n) => n.id === selected);
  const controls = <RunControls view={view} node={node} pending={pending} send={send} />;
  return (
    <div className="run-screen">
      <header className="top-bar">
        <p>
          <span className={`run-status state-${view.status}`}>{view.status}</span>
          {view.step ? <span className="run-step"> at {view.step}</span> : null}
        </p>
        <Why reason={view.park?.reason} next={view.park?.next} />
        <Why reason={view.reason} next={view.next} />
        {controls}
      </header>
      <div className="run-body">
        <Canvas view={view} selected={selected} onSelect={setSelected} />
        <aside className="node-panel">
          {node ? (
            <NodePanel node={node} resume={view.allowed.find((a) => a.id === 'resume')} pending={pending} send={send}>
              {node.id === view.park?.step ? <ParkPanel view={view} pending={pending} send={send} /> : null}
              {controls}
            </NodePanel>
          ) : (
            <p>Pick a step on the canvas to see it here.</p>
          )}
        </aside>
      </div>
      <Output summary={view.summary} />
      <Variables view={view} />
    </div>
  );
}

function Why({ reason, next }: { reason?: string; next?: string }) {
  return reason || next ? (
    <p className="run-reason">
      {reason}
      {next ? (
        <>
          {' '}
          Next: <code>{next}</code>
        </>
      ) : null}
    </p>
  ) : null;
}

/** The run's controls, always drawn; any other action Go allows is added after them. */
const RUN_ACTIONS: [string, string][] = [
  ['stop', 'Stop'],
  ['resume', 'Resume'],
  ['rerun', 'Re-run'],
  ['abandon', 'Abandon'],
];
const NODE_ACTIONS: [string, string][] = [['resume_from', 'Re-run node']];
/** Actions only the parked step's panel offers, with what they need: the gate's diff, or the answer. */
const PARK_ACTIONS = ['approve', 'answer'];

/**
 * The run's controls and the picked node's. A button is enabled only while Go
 * lists its action and no earlier one of this screen waits for its outcome,
 * and it sends exactly that action's argv.
 */
function RunControls({ view, node, pending, send }: { view: RunView; node?: GraphNode; pending: boolean; send: Send }) {
  // Abandon closes the run for good, so it asks once more.
  const [confirming, setConfirming] = useState(false);
  const button = ([id, label]: [string, string], allowed: Action[]) => {
    const action = allowed.find((a) => a.id === id);
    if (id === 'abandon' && confirming && action) {
      return (
        <span key={id} className="confirm">
          Close this run for good?{' '}
          <button
            className="confirm-abandon"
            data-action={id}
            disabled={pending}
            onClick={() => {
              setConfirming(false);
              send(action.argv);
            }}
          >
            Yes, abandon it
          </button>
          <button className="keep" onClick={() => setConfirming(false)}>
            Keep it
          </button>
        </span>
      );
    }
    return (
      <button
        key={id}
        className={`action-${id}`}
        data-action={id}
        disabled={!action || pending}
        onClick={() => action && (id === 'abandon' ? setConfirming(true) : send(action.argv))}
      >
        {label}
      </button>
    );
  };
  const others = (known: [string, string][], allowed: Action[]) =>
    allowed.filter((a) => !known.some(([id]) => id === a.id) && !PARK_ACTIONS.includes(a.id)).map((a): [string, string] => [a.id, a.id]);
  const nodeActions = node?.actions ?? [];
  return (
    <div className="run-controls">
      {[...RUN_ACTIONS, ...others(RUN_ACTIONS, view.allowed)].map((a) => button(a, view.allowed))}
      {[...NODE_ACTIONS, ...others(NODE_ACTIONS, nodeActions)].map((a) => button(a, nodeActions))}
    </div>
  );
}

type StepNode = Node<{ node: GraphNode; container: boolean }, 'step'>;
const NODE_TYPES = { step: Step };

function Canvas({ view, selected, onSelect }: { view: RunView; selected?: string; onSelect: (id: string | undefined) => void }) {
  const { nodes: steps, edges: links } = view.graph;
  // The graph's shape stays the same through a run, so its layout does too.
  const shape = JSON.stringify([steps.map((n) => [n.id, n.parent]), links]);
  const boxes = useMemo(() => place(view.graph), [shape]);
  const containers = new Set(steps.map((n) => n.parent));
  const nodes = steps.map((n): StepNode => {
    const { x, y, width, height } = boxes.get(n.id)!;
    return {
      id: n.id,
      type: 'step',
      parentId: n.parent,
      position: { x, y },
      width,
      height,
      selected: n.id === selected,
      data: { node: n, container: containers.has(n.id) },
    };
  });
  const edges = links.map((e) => ({ id: `${e.from} ${e.to}`, source: e.from, target: e.to, focusable: false }));
  const onNodesChange = (changes: NodeChange<StepNode>[]) => {
    const picks = changes.filter((c) => c.type === 'select');
    const picked = picks.find((c) => c.selected);
    if (picked) {
      onSelect(picked.id);
    } else if (picks.some((c) => c.id === selected)) {
      onSelect(undefined);
    }
  };
  // It opens on the step the run is at; the controls' fit view shows it all.
  const at = steps.some((n) => n.id === view.step) ? [{ id: view.step! }] : undefined;
  return (
    <div className="canvas">
      <ReactFlow
        nodes={nodes}
        edges={edges}
        nodeTypes={NODE_TYPES}
        onNodesChange={onNodesChange}
        nodesDraggable={false}
        nodesConnectable={false}
        deleteKeyCode={null}
        multiSelectionKeyCode={null}
        selectionKeyCode={null}
        minZoom={0.05}
        maxZoom={1.5}
        fitView
        fitViewOptions={{ nodes: at, maxZoom: 1 }}
      >
        <Controls showInteractive={false} />
        <MiniMap pannable zoomable nodeClassName={(n) => `state-${(n as StepNode).data.node.state}`} />
      </ReactFlow>
    </div>
  );
}

/** One step on the canvas: its title, state, role, agent, pass and badges. */
function Step({ data: { node, container } }: NodeProps<StepNode>) {
  const badges = [passOf(node), repairOf(node), ...node.badges].filter((b) => b !== undefined);
  return (
    <div className={`step state-${node.state}${container ? ' container' : ''}`} data-step={node.id} title={node.id}>
      <Handle type="target" position={Position.Top} isConnectable={false} />
      <div className="step-title">
        <strong>{node.label}</strong> <span className="step-state">{node.state}</span>
      </div>
      {roleOf(node) ? <div className="step-role">{roleOf(node)}</div> : null}
      <div className="step-badges">
        {node.agent ? (
          <span className="badge agent" title={agentName(node.agent)}>
            {agentName(node.agent)}
          </span>
        ) : null}
        {badges.map((b) => (
          <span className="badge" key={b}>
            {b}
          </span>
        ))}
      </div>
      <Handle type="source" position={Position.Bottom} isConnectable={false} />
    </div>
  );
}

/** The role the step ran as, else the one it declares. */
function roleOf(n: GraphNode): string | undefined {
  return n.agent?.role ?? n.role;
}

function agentName(a: NonNullable<GraphNode['agent']>): string {
  return a.model ? `${a.provider} ${a.model}` : a.provider;
}

function passOf(n: GraphNode): string | undefined {
  if (n.iteration === undefined) {
    return n.budget === undefined ? undefined : `up to ${n.budget} passes`;
  }
  return n.budget === undefined ? `pass ${n.iteration}` : `pass ${n.iteration} of ${n.budget}`;
}

function repairOf(n: GraphNode): string | undefined {
  return n.repair ? `repair ${n.repair.attempts} of ${n.repair.budget}` : undefined;
}

function duration(ms: number): string {
  const s = Math.round(ms / 1000);
  if (ms < 1000) {
    return `${ms} ms`;
  }
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`;
}

/** What gate.contracts parks with: the manifest, at its sha256 and HEAD, its documents and their diff. */
interface GatePark {
  manifest: string;
  manifest_sha256: string;
  git_sha: string;
  docs: { role: string; path: string; sha256: string; changed: boolean }[];
  diff: string;
  diff_truncated?: boolean;
}

/** What form.ask parks with: the question, the suggestions to pick from, and the questions still open. */
interface FormPark {
  n: number;
  question: string;
  options: string[];
  open_questions: string[];
}

/**
 * The parked step's own part of the node panel. At the contracts gate: the
 * documents and their diff, with Approve, which approves exactly the revision
 * shown; Stop, with the run's controls, leaves the gate open, and there is no
 * Reject (SA, Human input). At a question: Answer, Back and Skip.
 */
function ParkPanel({ view, pending, send }: { view: RunView; pending: boolean; send: Send }) {
  const park = view.park!;
  const approve = view.allowed.find((a) => a.id === 'approve');
  const answer = view.allowed.find((a) => a.id === 'answer');
  if (park.kind === 'approval' && approve && park.data) {
    return <GatePanel gate={park.data as GatePark} approve={approve} pending={pending} send={send} />;
  }
  if (park.kind === 'form' && answer && park.data) {
    const form = park.data as FormPark;
    // A new question starts with an empty answer.
    return <FormPanel key={form.n} form={form} answer={answer} pending={pending} send={send} />;
  }
  return null;
}

function GatePanel({ gate, approve, pending, send }: { gate: GatePark; approve: Action; pending: boolean; send: Send }) {
  return (
    <section className="gate-panel">
      <h3>Contracts gate</h3>
      <p>
        <code>{gate.manifest}</code> at sha256 <code>{gate.manifest_sha256}</code>, HEAD <code>{gate.git_sha}</code>
      </p>
      <ul className="gate-docs">
        {gate.docs.map((d) => (
          <li key={d.path} data-doc={d.path}>
            <code>{d.path}</code> ({d.role}){d.changed ? ', changed' : ''}
          </li>
        ))}
      </ul>
      <pre className="gate-diff">{gate.diff || 'No document changed.'}</pre>
      {gate.diff_truncated ? <p className="gate-truncated">The diff is cut short here; read the rest with git diff in the worktree.</p> : null}
      <button className="action-approve" data-action="approve" disabled={pending} onClick={() => send(approve.argv)}>
        Approve
      </button>
    </section>
  );
}

function FormPanel({ form, answer, pending, send }: { form: FormPark; answer: Action; pending: boolean; send: Send }) {
  const [text, setText] = useState('');
  const reply = (action: string, value?: string) => send(answer.argv, { answer: JSON.stringify(value === undefined ? { action } : { action, text: value }) });
  return (
    <section className="form-panel">
      <h3>Question {form.n}</h3>
      <p className="form-question">{form.question}</p>
      {form.options.length > 0 ? (
        <div className="form-options">
          {form.options.map((o) => (
            <label key={o}>
              <input type="radio" name="form-option" value={o} checked={text === o} onChange={() => setText(o)} /> {o}
            </label>
          ))}
        </div>
      ) : null}
      <textarea name="form-text" aria-label="Your answer" value={text} onChange={(e) => setText(e.target.value)} />
      {form.open_questions.length > 0 ? (
        <>
          <h4>Still open</h4>
          <ul className="form-open">
            {form.open_questions.map((q, i) => (
              <li key={i}>{q}</li>
            ))}
          </ul>
        </>
      ) : null}
      <div className="form-actions">
        <button data-action="answer" data-reply="answer" disabled={pending || text.trim() === ''} onClick={() => reply('answer', text)}>
          Answer
        </button>
        <button data-action="answer" data-reply="back" disabled={pending} onClick={() => reply('back')}>
          Back
        </button>
        <button data-action="answer" data-reply="skip" disabled={pending} onClick={() => reply('skip')}>
          Skip
        </button>
      </div>
    </section>
  );
}

/** The picked node: what it runs on, how its last run ended, and the controls. */
function NodePanel(props: { node: GraphNode; resume?: Action; pending: boolean; send: Send; children: React.ReactNode }) {
  const { node, resume } = props;
  const { agent, last_run: last } = node;
  const facts: [string, string | undefined][] = [
    ['State', node.state],
    ['Kind', node.kind],
    ['Role', roleOf(node)],
    ['CLI', agent?.provider],
    ['Model', agent && (agent.model ?? "the CLI's default")],
    ['Effort', agent && (agent.effort ?? "the CLI's default")],
    ['Account', agent?.account?.toString()],
    ['Pass', passOf(node)],
    ['Repairs', node.repair && `${repairOf(node)!.slice('repair '.length)} (${node.repair.phase})`],
    ['Badges', node.badges.join(', ') || undefined],
    ['Last run', last && `${last.outcome} in ${duration(last.duration_ms)}`],
    ['Tokens', last?.tokens && `${last.tokens.input} in, ${last.tokens.output} out`],
  ];
  return (
    <>
      <h2>{node.label}</h2>
      <p>
        <code>{node.id}</code>
      </p>
      <dl>
        {facts.map(([name, value]) =>
          value ? (
            <div key={name} data-fact={name}>
              <dt>{name}</dt>
              <dd>{value}</dd>
            </div>
          ) : null,
        )}
      </dl>
      {props.children}
      {resume?.params ? (
        <details className="resume-with">
          <summary>Resume on another role, provider, model or account</summary>
          <p>
            A role alone runs the step the run is at as that role. A provider or a model needs a role, and changes that role from the step the run is at on,
            whichever role that step runs as. An account applies to that step and to its provider&apos;s later steps. Which step you picked on the canvas
            makes no difference.
          </p>
          <ParamsForm params={resume.params} action={resume.id} label="Resume with these" disabled={props.pending} onSubmit={(values) => props.send(resume.argv, values)} />
        </details>
      ) : null}
    </>
  );
}

/** What the run's skill produced, from the run's summary (J10.3). */
function Output({ summary }: { summary: RunView['summary'] }) {
  const { handoff, answer } = summary ?? {};
  if (!handoff && !answer) {
    return null;
  }
  const list = (title: string, items: string[] | undefined) =>
    items && items.length > 0 ? (
      <>
        <h3>{title}</h3>
        <ul>
          {items.map((s, i) => (
            <li key={i}>{s}</li>
          ))}
        </ul>
      </>
    ) : null;
  return (
    <section className="run-output">
      <h2>Output</h2>
      {handoff ? <p>{handoff.summary}</p> : null}
      {list('Database changes', handoff?.db_changes)}
      {list('For you to do', handoff?.operator_actions)}
      {answer ? (
        <>
          <p>
            <code>{answer.path}</code>
          </p>
          <pre>{JSON.stringify(answer.document, null, 2)}</pre>
        </>
      ) : null}
    </section>
  );
}

/** The run's parameters and the values its steps captured. */
function Variables({ view }: { view: RunView }) {
  const rows = [
    ...Object.entries(view.params ?? {}).map(([name, value]) => ({ name, value })),
    ...view.variables,
  ];
  return (
    <details className="variables">
      <summary>Run variables ({rows.length})</summary>
      <p>
        Run folder: <code>{view.dir}</code>
      </p>
      <dl>
        {rows.map((v, i) => (
          <div key={i} data-variable={v.name}>
            <dt>{v.name}</dt>
            <dd>
              <pre>{typeof v.value === 'string' ? v.value : JSON.stringify(v.value, null, 2)}</pre>
            </dd>
          </div>
        ))}
      </dl>
    </details>
  );
}
