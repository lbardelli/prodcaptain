// Run (ADR-017): the run's header and controls, the next-step bar, its steps
// top to bottom, and three tabs: This step, Output and Variables. All of it is
// as `prodcaptain status <run> --json --graph` gives it. Go computes the graph,
// each step's card, the display status, the next step and its main action,
// and the actions the run allows now, with why the others wait; this places
// and draws them, and enables exactly those actions (J5.1, P22). Below a
// narrow width the screen is one column, with Steps as a fourth tab.
import { useEffect, useMemo, useRef, useState } from 'react';
import { Controls, Handle, Position, ReactFlow, ReactFlowProvider, useReactFlow } from '@xyflow/react';
import type { Node, NodeChange, NodeProps } from '@xyflow/react';
import { place } from './layout';
import { FormPanel, FormPark } from './Form';
import { ConfirmDialog, contractsMain, GatedButton, NextStepBar, ParamsForm, Send, startThere, StatusPill, usePending } from './parts';
import type { Action, GateView, GraphNode, MainAction, NextAction, RunContract, RunView } from './protocol';
import type { Host } from './App';

/** The tabs of the right-hand side, and Steps, which is a tab when the panel is narrow. */
type Tab = 'steps' | 'step' | 'output' | 'variables';
const TAB_LABELS: Record<Tab, string> = { steps: 'Steps', step: 'This step', output: 'Output', variables: 'Variables' };

/** The places a main action opens on this screen, and the tab each is on. */
const PLACES: Record<string, Tab> = { review: 'step', question: 'step', output: 'output' };

export function Run({ view, send: post, host, narrow }: { view: RunView; send: Send; host: Host; narrow: boolean }) {
  // The step the operator picked: none yet (undefined), a step, or none
  // once they unpicked one (null). Until then it is the step the run is at.
  const [picked, setPicked] = useState<string | null>();
  const [tab, setTab] = useState<Tab>('step');
  const [pending, send] = usePending(post);
  const current = currentStep(view);
  const selected = picked === undefined ? current : (picked ?? undefined);
  const node = view.graph.nodes.find((n) => n.id === selected);
  const main = view.next_step.main;

  // A narrow panel shows Steps as a tab; a wide one beside the tabs.
  const shown: Tab = !narrow && tab === 'steps' ? 'step' : tab;
  const goTo = (place: Tab) => {
    setPicked(undefined);
    setTab(place);
  };
  const onMain = () => {
    if (!main) {
      return;
    }
    if (main.id === 'start' && main.workflow) {
      // In the project that holds the contracts, when it is another one (issue 182).
      if (main.worktree) {
        host.openProject(main.worktree, startThere(main.workflow, main.values));
      } else {
        host.navigate({ screen: 'start', workflow: main.workflow, values: main.values });
      }
      return;
    }
    if (contractsMain(main, send, host.navigate, host.openProject)) {
      return;
    }
    const action = view.allowed.find((a) => a.id === main.id);
    if (action) {
      send(action.argv);
    } else if (PLACES[main.id]) {
      goTo(PLACES[main.id]);
    }
  };
  const tabs: Tab[] = narrow ? ['steps', 'step', 'output', 'variables'] : ['step', 'output', 'variables'];
  const canvas = (
    <Steps view={view} selected={selected} current={current} onSelect={(id) => setPicked(id ?? null)} onShow={() => setTab('step')} />
  );
  return (
    <div className="run-screen" data-display={view.display_status}>
      <header className="run-header">
        <div>
          <div className="run-title">
            <h1>{view.title || view.workflow}</h1>
            <StatusPill status={view.display_status} />
          </div>
          <p className="subtitle quiet">
            <span className="mono">{view.run_id}</span> · started {view.created_at}
          </p>
        </div>
        <div className="run-controls">
          {view.journeys ? (
            <button className="open-builder" onClick={() => host.navigate({ screen: 'journeys', runId: view.run_id })}>
              Open the journey builder
            </button>
          ) : null}
          <RunControls view={view} pending={pending} send={send} />
        </div>
      </header>
      <NextStepBar next={view.next_step} onMain={onMain} mainDisabled={pending && !!main && !PLACES[main.id] && main.id !== 'open_gate'} short={narrow} />
      <div className="run-body">
        {narrow ? null : (
          <section className="steps-side" aria-label="Steps">
            {canvas}
          </section>
        )}
        <section className="detail-side">
          <div className="tabs" role="tablist">
            {tabs.map((t) => (
              <button key={t} role="tab" id={`tab-${t}`} aria-selected={shown === t} aria-controls={`panel-${t}`} onClick={() => setTab(t)}>
                {TAB_LABELS[t]}
              </button>
            ))}
          </div>
          <div className="tab-panel" role="tabpanel" id={`panel-${shown}`} aria-labelledby={`tab-${shown}`}>
            {shown === 'steps' ? canvas : null}
            {shown === 'step' ? (
              node ? (
                <ThisStep view={view} node={node} pending={pending} send={send} host={host} />
              ) : (
                <p className="quiet">Pick a step to see it here.</p>
              )
            ) : null}
            {shown === 'output' ? <Output summary={view.summary} next={view.next_actions} contracts={view.contracts} host={host} send={send} /> : null}
            {shown === 'variables' ? <Variables view={view} /> : null}
          </div>
        </section>
      </div>
    </div>
  );
}

/** The step the screen opens on: the one the run waits at, else the one it is at. */
function currentStep(view: RunView): string | undefined {
  const at = view.park?.step ?? view.step;
  return at && view.graph.nodes.some((n) => n.id === at) ? at : undefined;
}

/**
 * The run's controls (architecture, The layout): Stop and Abandon in the
 * header while the run allows them, beside More actions, which holds the
 * others, and Stop and Abandon while the run doesn't allow them, with why.
 */
const HEADER_ACTIONS: [string, string][] = [
  ['stop', 'Stop'],
  ['abandon', 'Abandon…'],
];
const MENU_ACTIONS: [string, string][] = [
  ['resume', 'Resume'],
  ['rerun', 'Re-run'],
  ['delete', 'Delete…'],
];
/** The actions that ask once more before they run: what each asks, and its yes. */
const CONFIRMS: Record<string, { title: string; body: string; yes: string }> = {
  abandon: {
    title: 'Abandon this run?',
    body: "Abandon closes the run for good: it can't be resumed. Its files, commits and pull request stay. Stop keeps it for later.",
    yes: 'Yes, abandon it',
  },
  delete: { title: "Delete this run's folder?", body: "This can't be undone. Git and GitHub keep what it delivered.", yes: 'Yes, delete it' },
};
/** Actions only the step's own part offers: the gate's approval, the answer. */
const PARK_ACTIONS = ['approve', 'answer'];
/** The labels of the actions More actions holds only while Go lists them. */
const OTHER_LABELS: Record<string, string> = { fix_handoff: 'Ask the agent to fix its handoff' };

/**
 * The run's controls. A button is enabled only while Go lists its action and
 * no earlier one of this screen waits for its outcome, and it sends exactly
 * that action's argv. One Go doesn't allow now is disabled, and says when it
 * becomes available. More actions also opens resuming on another role,
 * provider, model or account.
 */
export function RunControls({ view, pending, send }: { view: RunView; pending: boolean; send: Send }) {
  const [confirming, setConfirming] = useState<Action>();
  const [open, setOpen] = useState(false);
  const [overrides, setOverrides] = useState(false);
  const menu = useRef<HTMLDivElement>(null);
  // The menu closes on Escape, and on a click anywhere outside it.
  useEffect(() => {
    if (!open) {
      return;
    }
    const outside = (e: MouseEvent) => {
      if (!menu.current?.contains(e.target as globalThis.Node)) {
        setOpen(false);
      }
    };
    const escape = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', outside);
    document.addEventListener('keydown', escape);
    return () => {
      document.removeEventListener('mousedown', outside);
      document.removeEventListener('keydown', escape);
    };
  }, [open]);
  const allowed = (id: string) => view.allowed.find((a) => a.id === id);
  const run = (a: Action) => {
    setOpen(false);
    if (CONFIRMS[a.id]) {
      setConfirming(a);
    } else {
      send(a.argv);
    }
  };
  const item = ([id, label]: [string, string]) => {
    const a = allowed(id);
    return (
      <div key={id}>
        <GatedButton id={id} label={label} allowed={!!a} why={view.unavailable?.[id]} disabled={pending} onClick={() => a && run(a)} />
        {a ? null : <span className="unavailable">{view.unavailable?.[id]}</span>}
      </div>
    );
  };
  const known = [...HEADER_ACTIONS, ...MENU_ACTIONS].map(([id]) => id).concat(PARK_ACTIONS);
  const others = view.allowed.filter((a) => !known.includes(a.id));
  const resume = allowed('resume');
  return (
    <div className="run-controls">
      {HEADER_ACTIONS.map(([id, label]) => {
        const a = allowed(id);
        return a ? (
          <button key={id} className={`action-${id}${id === 'abandon' ? ' danger' : ''}`} data-action={id} disabled={pending} onClick={() => run(a)}>
            {label}
          </button>
        ) : null;
      })}
      <div className="more-actions" ref={menu}>
        <button className="more" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)}>
          More actions ▾
        </button>
        {open ? (
          <div className="menu" role="menu">
            {HEADER_ACTIONS.filter(([id]) => !allowed(id)).map(item)}
            {MENU_ACTIONS.map(item)}
            {resume?.params ? (
              <div>
                <button
                  className="resume-overrides"
                  data-action="resume-with"
                  disabled={pending}
                  onClick={() => {
                    setOpen(false);
                    setOverrides(true);
                  }}
                >
                  Resume on another role, model or account…
                </button>
              </div>
            ) : null}
            {others.map((a) => item([a.id, OTHER_LABELS[a.id] ?? a.id]))}
          </div>
        ) : null}
      </div>
      {overrides && resume?.params ? (
        <section className="resume-with" aria-label="Resume on another role, provider, model or account">
          <h3>Resume on another role, provider, model or account</h3>
          <p className="helper">
            A role alone runs the step the run is at as that role. A provider or a model needs a role, and changes that role from the step the run is at on,
            whichever role that step runs as. An account applies to that step and to its provider&apos;s later steps.
          </p>
          <ParamsForm
            params={resume.params}
            action={resume.id}
            label="Resume with these"
            disabled={pending}
            onSubmit={(values) => {
              setOverrides(false);
              send(resume.argv, values);
            }}
          />
          <button className="keep" onClick={() => setOverrides(false)}>
            Cancel
          </button>
        </section>
      ) : null}
      {confirming ? (
        <ConfirmDialog
          {...CONFIRMS[confirming.id]}
          action={confirming.id}
          disabled={pending}
          onKeep={() => setConfirming(undefined)}
          onYes={() => {
            setConfirming(undefined);
            send(confirming.argv);
          }}
        />
      ) : null}
    </div>
  );
}

type StepNode = Node<{ node: GraphNode; container: boolean }, 'step'>;
const NODE_TYPES = { step: Step };

/** The steps, top to bottom, with Go to current step. */
function Steps(props: { view: RunView; selected?: string; current?: string; onSelect: (id: string | undefined) => void; onShow: () => void }) {
  return (
    <ReactFlowProvider>
      <StepsCanvas {...props} />
    </ReactFlowProvider>
  );
}

function StepsCanvas({ view, selected, current, onSelect, onShow }: { view: RunView; selected?: string; current?: string; onSelect: (id: string | undefined) => void; onShow: () => void }) {
  const { nodes: steps, edges: links } = view.graph;
  const flow = useReactFlow();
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
      ariaLabel: `${n.number ? `Step ${n.number}: ` : ''}${n.label}, ${n.card.status}`,
      data: { node: n, container: containers.has(n.id) },
    };
  });
  const edges = links.map((e) => ({ id: `${e.from} ${e.to}`, source: e.from, target: e.to, focusable: false, markerEnd: 'arrow' }));
  const onNodesChange = (changes: NodeChange<StepNode>[]) => {
    const picks = changes.filter((c) => c.type === 'select');
    const picked = picks.find((c) => c.selected);
    if (picked) {
      onSelect(picked.id);
      onShow();
    } else if (picks.some((c) => c.id === selected)) {
      onSelect(undefined);
    }
  };
  // It opens on the step the run is at; Fit view shows them all.
  const at = current ? [{ id: current }] : undefined;
  const goToCurrent = () => {
    onSelect(current);
    if (current) {
      void flow.fitView({ nodes: [{ id: current }], maxZoom: 1, duration: 200 });
    }
  };
  return (
    <>
      <div className="steps-head">
        <h2>Steps</h2>
        <button className="go-current" disabled={!current} onClick={goToCurrent}>
          Go to current step
        </button>
      </div>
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
        </ReactFlow>
      </div>
    </>
  );
}

/** One step card: its number, name, who runs it and its status, as Go words them. */
function Step({ data: { node, container } }: NodeProps<StepNode>) {
  const card = node.card;
  if (container) {
    return (
      <div className={`step group tone-${card.tone}`} data-step={node.id} title={node.id}>
        <Handle type="target" position={Position.Top} isConnectable={false} />
        <div className="step-text">
          <span className="step-name">{card.group ?? node.label}</span>
          <span className="step-status">{card.status}</span>
        </div>
        <Handle type="source" position={Position.Bottom} isConnectable={false} />
      </div>
    );
  }
  return (
    <div className={`step tone-${card.tone}`} data-step={node.id} data-state={node.state} title={node.id}>
      <Handle type="target" position={Position.Top} isConnectable={false} />
      {node.number ? <span className="icon step-number">{node.number}</span> : null}
      <div className="step-text">
        <span className="step-name">{node.label}</span>
        {card.who ? <span className="step-who">{card.who}</span> : null}
        <span className="step-status step-state">{card.status}</span>
      </div>
      <Handle type="source" position={Position.Bottom} isConnectable={false} />
    </div>
  );
}

/** The role the step ran as, else the one it declares. */
function roleOf(n: GraphNode): string | undefined {
  return n.agent?.role ?? n.role;
}

function passOf(n: GraphNode): string | undefined {
  if (n.iteration === undefined) {
    return n.budget === undefined ? undefined : `up to ${n.budget} passes`;
  }
  return n.budget === undefined ? `pass ${n.iteration}` : `pass ${n.iteration} of ${n.budget}`;
}

function repairOf(n: GraphNode): string | undefined {
  return n.repair ? `${n.repair.attempts} of ${n.repair.budget}` : undefined;
}

function duration(ms: number): string {
  const s = Math.round(ms / 1000);
  if (ms < 1000) {
    return `${ms} ms`;
  }
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`;
}

/**
 * This step: what the picked step is and how its last run went; at the step
 * the run waits at, the documents to approve or the question to answer; and
 * re-running the run from it.
 */
function ThisStep({ view, node, pending, send, host }: { view: RunView; node: GraphNode; pending: boolean; send: Send; host: Host }) {
  const { agent, last_run: last } = node;
  const rerunStep = node.actions.find((a) => a.id === 'resume_from');
  const parked = node.id === view.park?.step;
  const facts: [string, string | undefined][] = [
    ['Status', node.card.status],
    ['Who', node.card.who],
    ['Kind', node.kind],
    ['Role', roleOf(node)],
    ['CLI', agent?.provider],
    ['Model', agent && (agent.model ?? "the CLI's default")],
    ['Effort', agent && (agent.effort ?? "the CLI's default")],
    ['Account', agent?.account?.toString()],
    ['Pass', passOf(node)],
    ['Repairs', node.repair && `${repairOf(node)} (${node.repair.phase})`],
    ['Badges', node.badges.join(', ') || undefined],
    ['Last run', last && `${last.outcome} in ${duration(last.duration_ms)}`],
    ['Tokens', last?.tokens && `${last.tokens.input} in, ${last.tokens.output} out`],
  ];
  return (
    <div className="this-step" data-node={node.id}>
      <h2>
        {node.number ? `${node.number}. ` : ''}
        {node.label}
      </h2>
      {parked ? <ParkPanel view={view} main={node.main} pending={pending} send={send} host={host} /> : null}
      {parked && (view.park?.reason || view.park?.next) ? <Why reason={view.park?.reason} next={view.park?.next} /> : null}
      {!parked && node.id === view.step && (view.reason || view.next) ? <Why reason={view.reason} next={view.next} /> : null}
      <dl className="node-facts">
        {facts.map(([name, value]) =>
          value ? (
            <div key={name} data-fact={name}>
              <dt>{name}</dt>
              <dd>{value}</dd>
            </div>
          ) : null,
        )}
        <div data-fact="ID">
          <dt>ID</dt>
          <dd>
            <code>{node.id}</code>
          </dd>
        </div>
      </dl>
      <div className="step-actions">
        <GatedButton
          id="resume_from"
          label={`Re-run ${node.label} from here`}
          allowed={!!rerunStep}
          why={node.unavailable?.resume_from}
          disabled={pending}
          onClick={() => rerunStep && send(rerunStep.argv)}
        />
      </div>
    </div>
  );
}

function Why({ reason, next }: { reason?: string; next?: string }) {
  return (
    <p className="run-reason">
      {reason}
      {next ? (
        <>
          {' '}
          Next: <code>{next}</code>
        </>
      ) : null}
    </p>
  );
}

/**
 * The parked step's own part. At the contracts gate: the documents, each
 * opened in the editor, and Approve this version, which approves exactly
 * the revision shown; Stop and Abandon are in the run's controls, and there
 * is no Reject (SA, Human input). At a question: Answer, Back and Skip.
 */
export function ParkPanel({ view, main, pending, send, host, done }: { view: RunView; main?: MainAction; pending: boolean; send: Send; host?: Host; done?: string }) {
  const park = view.park!;
  const answer = view.allowed.find((a) => a.id === 'answer');
  if (park.kind === 'approval' && view.gate) {
    return <GatePanel runId={view.run_id} gate={view.gate} main={main} pending={pending} send={send} host={host} diff={(park.data as { diff?: string } | undefined)?.diff} />;
  }
  if (park.kind === 'form' && answer && park.data) {
    const form = park.data as FormPark;
    // A new question starts with an empty answer.
    return <FormPanel key={form.n} form={form} answer={answer} pending={pending} send={send} done={done} />;
  }
  return null;
}

/** What each document's change reads as. */
const CHANGES: Record<string, string> = { changed: 'Changed', new: 'New', unchanged: 'Unchanged' };

/** Beside the journeys document: what it leaves open, and what no journey covers. */
function DocPending({ doc }: { doc: GateView['documents'][number] }) {
  const parts: [string, string, string[] | undefined][] = [
    ['not-covered', 'Not covered by any journey', doc.not_covered],
    ['open-questions', 'Open questions', doc.open_questions],
  ];
  if (!parts.some(([, , list]) => list && list.length > 0)) {
    return null;
  }
  return (
    <div className="doc-pending">
      {parts.map(([cls, title, list]) =>
        list && list.length > 0 ? (
          <div key={cls} className={`doc-${cls}`}>
            <h5>{title}</h5>
            <ul>
              {list.map((q, i) => (
                <li key={i}>{q}</li>
              ))}
            </ul>
          </div>
        ) : null,
      )}
    </div>
  );
}

function GatePanel(props: { runId: string; gate: GateView; main?: MainAction; pending: boolean; send: Send; host?: Host; diff?: string }) {
  const { gate, host } = props;
  const contracts = gate.documents.filter((d) => d.kind === 'contract');
  const references = gate.documents.filter((d) => d.kind === 'reference');
  const list = (title: string, docs: GateView['documents']) =>
    docs.length > 0 ? (
      <>
        <h4>{title}</h4>
        <ul className="gate-docs">
          {docs.map((d) => (
            <li key={d.path} data-doc={d.path} data-change={d.change}>
              <div className="row-main">
                <strong>{d.name}</strong>
                <span className="quiet mono">{d.path}</span>
                {d.note ? <span className="doc-note quiet">{d.note}</span> : null}
              </div>
              <span className={`doc-change-${d.change}`}>{CHANGES[d.change] ?? d.change}</span>
              {host ? (
                <button className="open-doc" data-open={d.open} onClick={() => host.openDoc(props.runId, d.path)}>
                  {d.open === 'diff' ? 'Open diff' : 'Open'}
                </button>
              ) : null}
              <DocPending doc={d} />
            </li>
          ))}
        </ul>
      </>
    ) : null;
  return (
    <section className="gate-panel" aria-label={gate.title}>
      <h3>{gate.title}</h3>
      <p>{gate.line}</p>
      {list('Contract documents', contracts)}
      {list('For reference', references)}
      <details className="gate-version">
        <summary>The version you approve</summary>
        <p className="helper">
          <code>{gate.manifest}</code> at sha256 <code>{gate.manifest_sha256}</code>, HEAD <code>{gate.git_sha}</code>
        </p>
        {props.diff !== undefined ? <pre className="gate-diff">{props.diff || 'No document changed.'}</pre> : null}
      </details>
      {gate.approve ? (
        <button className="primary wide action-approve" data-action="approve" disabled={props.pending} onClick={() => props.send(gate.approve!.argv)}>
          {props.main?.label ?? 'Approve this version'}
        </button>
      ) : null}
      <p className="helper gate-footer">{gate.footer}</p>
    </section>
  );
}

/** What the run's skill produced, from the run's summary (J10.3). */
function Output({
  summary,
  next,
  contracts,
  host,
  send,
}: {
  summary: RunView['summary'];
  next?: NextAction[];
  contracts?: RunContract[];
  host: Host;
  send: Send;
}) {
  const { handoff, answer, pr } = summary ?? {};
  const navigate = host.navigate;
  if (!handoff && !answer && !pr && !next?.length && !contracts) {
    return <p className="quiet run-output-empty">The run has no output yet.</p>;
  }
  const list = (title: string, items: string[] | undefined) =>
    items && items.length > 0 ? (
      <>
        <h3>{title}</h3>
        <ul className="bullets">
          {items.map((s, i) => (
            <li key={i}>{s}</li>
          ))}
        </ul>
      </>
    ) : null;
  return (
    <section className="run-output">
      {pr ? <PullRequest pr={pr} /> : null}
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
      {contracts ? <RunContracts contracts={contracts} /> : null}
      {next?.length ? (
        <>
          <h3>Next actions</h3>
          <ul className="next-actions">
            {next.map((a) => (
              <li key={a.id} data-next={a.id}>
                <span className="row-main">
                  <strong>{a.label}</strong>
                  <span className="quiet">{a.why}</span>
                </span>
                {a.worktree ? (
                  <button onClick={() => host.openProject(a.worktree!, startThere(a.workflow, a.values))}>Open project {a.project}</button>
                ) : a.workflow === 'save-contracts' ? (
                  // Hidden from Start a run: one confirmation opens the pull request (issue 191).
                  <button onClick={() => send(['run', 'save-contracts'], a.values)}>{a.label}</button>
                ) : !a.workflow ? (
                  a.url ? (
                    <a href={a.url}>Open pull request</a>
                  ) : null
                ) : a.workflow === 'approve-contracts' ? (
                  // Hidden from Start a run: the Contracts screen reviews them.
                  <button onClick={() => navigate({ screen: 'contracts' })}>Open Contracts</button>
                ) : (
                  <button onClick={() => navigate({ screen: 'start', workflow: a.workflow, values: a.values })}>Open in Start a run</button>
                )}
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </section>
  );
}

/** Each contract state in plain words, on a completed onboarding (issue 182). */
const CONTRACT_STATES: Record<string, string> = {
  approved: 'Approved',
  changed: 'Changed since its approval',
  not_approved: 'Not approved',
  unknown: 'Unknown',
};

/**
 * A completed onboarding's contract documents as they are now (J1b.8, issue 182):
 * each approved, drafted and waiting for approval, or missing, with the
 * project that holds it. None mapped says so.
 */
function RunContracts({ contracts }: { contracts: RunContract[] }) {
  return (
    <>
      <h3>Contracts</h3>
      {contracts.length === 0 ? (
        <p className="quiet run-contracts-none">No contract documents are mapped.</p>
      ) : (
        <ul className="run-contracts">
          {contracts.map((c) => {
            const state = c.missing ? 'Missing' : c.drafted && c.state !== 'approved' ? 'Drafted, not approved' : (CONTRACT_STATES[c.state] ?? c.state);
            return (
              <li key={c.path} data-path={c.path} data-state={c.missing ? 'missing' : c.state}>
                <strong className="mono">{c.path}</strong> <span className="quiet">{c.role}</span> <span className="pill">{state}</span> <span className="quiet">{c.project}</span>
              </li>
            );
          })}
        </ul>
      )}
    </>
  );
}

/** The pull request the run opened, as its summary names it. */
export function PullRequest({ pr }: { pr: { number: number; url: string } }) {
  return (
    <p className="run-pr">
      Pull request: <a href={pr.url}>#{pr.number}</a>
    </p>
  );
}

/** The run's parameters and the values its steps captured. */
function Variables({ view }: { view: RunView }) {
  const rows = [...Object.entries(view.params ?? {}).map(([name, value]) => ({ name, value })), ...view.variables];
  return (
    <section className="variables">
      <p className="helper">
        Run folder: <code>{view.dir}</code>
      </p>
      {rows.length === 0 ? <p className="quiet">The run has no variables yet.</p> : null}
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
    </section>
  );
}
