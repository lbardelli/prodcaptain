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
import { AskPanel, isAskPark } from './Ask';
import { FormPanel, FormPark } from './Form';
import { ConfirmDialog, contractsMain, GatedButton, NextStepBar, ParamsForm, Send, startThere, StatusPill, usePending } from './parts';
import { AddCheckForm, ChecksPanel, isChecksPark } from './Checks';
import { isPermissionsPark, PermissionsPanel } from './Permissions';
import type { Action, CriteriaCommands, Explained, GatePR, GateView, GraphNode, MainAction, MilestoneOutput, MilestonePromotion, MilestoneRound, Publication, PublishedIssue, RunContract, RunForm, RunView, SecretReview, UnconfirmedCriterion } from './protocol';
import type { Host } from './App';
import { criterionText, skippedText } from './protocol';

/** The tabs of the right-hand side, and Steps, which is a tab when the panel is narrow. */
type Tab = 'steps' | 'step' | 'output' | 'variables';
const TAB_LABELS: Record<Tab, string> = { steps: 'Steps', step: 'This step', output: 'Output', variables: 'Variables' };

/** The places a main action opens on this screen, and the tab each is on. */
const PLACES: Record<string, Tab> = { review: 'step', question: 'step', output: 'output', record_outcomes: 'output' };

export function Run({
  view,
  send: post,
  host,
  narrow,
  form,
  onOpened,
}: {
  view: RunView;
  send: Send;
  host: Host;
  narrow: boolean;
  form?: RunForm;
  /** Called once the screen is built on its route's form, so no reload opens it again. */
  onOpened?: () => void;
}) {
  // The step the operator picked: none yet (undefined), a step, or none
  // once they unpicked one (null). Until then it is the step the run is at.
  const [picked, setPicked] = useState<string | null>();
  // Record outcomes opens the screen on Output, where the criteria are (J5.7, issue 289).
  const [tab, setTab] = useState<Tab>(form === 'record_outcomes' ? 'output' : 'step');
  const [pending, send] = usePending(post);
  // Add a check's form, once its button is pressed, or from the start when
  // the route asks for it, as the sidebar's Add a check does (J1.4, issue 198).
  const [adding, setAdding] = useState<MainAction | undefined>(() => (form === 'add_check' ? addCheckOf(view) : undefined));
  // The main action that asks once more before it runs, once its button is pressed.
  const [confirming, setConfirming] = useState<Action>();
  // Only when the screen is built: form is read then, as adding is.
  useEffect(() => {
    if (form !== undefined) {
      onOpened?.();
    }
  }, []);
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
    if (main.id === 'add_check') {
      setAdding(main);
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
    if (action && CONFIRMS[action.id]) {
      // Asks once more, as from More actions: removing a stale registration (J5.10).
      setConfirming(action);
    } else if (action) {
      send(action.argv);
    } else if (PLACES[main.id]) {
      goTo(PLACES[main.id]);
    }
  };
  const tabs: Tab[] = narrow ? ['steps', 'step', 'output', 'variables'] : ['step', 'output', 'variables'];
  // Go to current step: the step the run is at, followed as the run moves
  // on, on This step; in a narrow panel the Steps tab stays, with its card in
  // view (issue 190).
  const follow = () => {
    setPicked(undefined);
    if (!narrow) {
      setTab('step');
    }
  };
  const canvas = (
    <Steps
      view={view}
      selected={selected}
      current={current}
      ended={ENDED.includes(view.display_status)}
      onSelect={(id) => setPicked(id ?? null)}
      onShow={() => setTab('step')}
      onFollow={follow}
    />
  );
  const context = runContext(view);
  const time = runTime(view);
  return (
    <div className="run-screen" data-display={view.display_status}>
      <header className="run-header">
        <div className="run-heading">
          <div className="run-title">
            <h1>{runHeading(view)}</h1>
            <StatusPill status={view.display_status} />
          </div>
          <p className="subtitle quiet">
            {context ? (
              <>
                <span className="run-context">{context}</span> ·{' '}
              </>
            ) : null}
            <span className="mono run-id">{view.run_id}</span>
            {time ? (
              <>
                {' · '}
                <time dateTime={time.at} title={time.at}>
                  {time.text}
                </time>
              </>
            ) : null}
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
      <NextStepBar next={view.next_step} onMain={onMain} mainDisabled={pending && !!main && !PLACES[main.id] && main.id !== 'open_gate' && main.id !== 'add_check' && main.id !== 'answer_setup'} short={narrow}>
        {view.next_step.also?.id === 'add_check' ? (
          <button className="also-action" data-also={view.next_step.also.id} onClick={() => setAdding(view.next_step.also)}>
            {narrow ? view.next_step.also.short : view.next_step.also.label}
          </button>
        ) : null}
      </NextStepBar>
      {view.secret_review ? <SecretReviewPanel runId={view.run_id} review={view.secret_review} pending={pending} send={send} host={host} /> : null}
      {view.criteria_commands ? <CriteriaCommandsWarning commands={view.criteria_commands} /> : null}
      {adding ? <AddCheckForm main={adding} pending={pending} send={send} onDone={() => setAdding(undefined)} /> : null}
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
            {shown === 'output' ? <Output view={view} host={host} send={send} onAddCheck={setAdding} /> : null}
            {shown === 'variables' ? <Variables view={view} /> : null}
          </div>
        </section>
      </div>
    </div>
  );
}

/**
 * The header's heading (issue 320): the issue the run works on, its number
 * after a number sign and then its title, or its number alone before a saved
 * file gives its title; a run without a single issue shows its workflow.
 */
export function runHeading(view: Pick<RunView, 'issue' | 'title' | 'workflow'>): string {
  if (view.issue) {
    return view.issue.title ? `#${view.issue.number} ${view.issue.title}` : `#${view.issue.number}`;
  }
  return view.title || view.workflow;
}

/** What the header says of the run's work besides its heading: an issue run's workflow, or a milestone run's milestone. */
function runContext(view: RunView): string | undefined {
  if (view.issue) {
    return view.title || view.workflow;
  }
  const milestone = view.milestone?.milestone.title ?? view.params?.milestone;
  return milestone ? `Milestone ${milestone}` : undefined;
}

/**
 * The header's time (issue 320): when the run first started, which a resume
 * keeps, else when it was created, in the operator's locale and time zone,
 * as `Started 29 Dec 2026 at 08:26`; at is the recorded UTC time. Undefined
 * with neither. locale and timeZone are the operator's unless given.
 */
export function runTime(view: Pick<RunView, 'started_at' | 'created_at'>, locale?: string, timeZone?: string): { text: string; at: string } | undefined {
  const parse = (s?: string): Date | undefined => {
    const d = s ? new Date(s) : undefined;
    // Go writes a time it doesn't have as year 1.
    return d && !Number.isNaN(d.getTime()) && d.getUTCFullYear() > 1 ? d : undefined;
  };
  const started = parse(view.started_at);
  const d = started ?? parse(view.created_at);
  if (!d) {
    return undefined;
  }
  const day = new Intl.DateTimeFormat(locale, { day: 'numeric', month: 'short', year: 'numeric', timeZone }).format(d);
  const clock = new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit', timeZone }).format(d);
  return { text: `${started ? 'Started' : 'Created'} ${day} at ${clock}`, at: (started ? view.started_at : view.created_at) ?? '' };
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
  // J5.10 (issue 319): only the registration that holds the run's branch, whose folder is gone, is removed.
  remove_stale: {
    title: 'Remove the stale registration?',
    body: "Git still registers a checkout whose folder is gone, and it holds this run's branch. Only that registration is removed, never another, and no files are. Then the run resumes.",
    yes: 'Yes, remove it',
  },
};
/** Actions only the step's own part offers: the gate's approval, the answer. */
const PARK_ACTIONS = ['approve', 'answer'];
/** The labels of the actions More actions holds only while Go lists them. */
const OTHER_LABELS: Record<string, string> = {
  fix_handoff: 'Ask the agent to fix its handoff',
  recover: 'Recover the worktree',
  remove_stale: 'Remove the stale registration…',
};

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

type StepsProps = {
  view: RunView;
  selected?: string;
  current?: string;
  /** The run has ended: there is no current step to go to. */
  ended: boolean;
  onSelect: (id: string | undefined) => void;
  onShow: () => void;
  onFollow: () => void;
};

/** The steps, top to bottom, with Go to current step. */
function Steps(props: StepsProps) {
  return (
    <ReactFlowProvider>
      <StepsCanvas {...props} />
    </ReactFlowProvider>
  );
}

/** The card of the step id on the canvas in box. */
function cardIn(box: HTMLElement | null, id: string): Element | null | undefined {
  return box?.querySelector(`.react-flow__node[data-id="${id.replace(/["\\]/g, '\\$&')}"]`);
}

function StepsCanvas({ view, selected, current, ended, onSelect, onShow, onFollow }: StepsProps) {
  const { nodes: steps, edges: links } = view.graph;
  const flow = useReactFlow();
  const box = useRef<HTMLDivElement>(null);
  // The canvas follows the step the run is at until the operator moves the
  // canvas or picks another step; Go to current step follows it again.
  const [following, setFollowing] = useState(true);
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
      // The size it is drawn at, so a refresh never sends the card back to
      // unmeasured: refreshes close together would leave it so, without its
      // links and out of reach of Go to current step (issue 3).
      measured: { width, height },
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
      setFollowing(picked.id === current);
      onSelect(picked.id);
      onShow();
    } else if (picks.some((c) => c.id === selected)) {
      onSelect(undefined);
    }
  };
  // It opens on the step the run is at; Fit view shows them all.
  const at = current ? [{ id: current }] : undefined;
  const centre = (id: string) => flow.fitView({ nodes: [{ id }], maxZoom: 1, duration: 200 });
  // As the run moves on, the canvas goes with it, while it follows.
  const seen = useRef(current);
  useEffect(() => {
    if (current === seen.current) {
      return;
    }
    seen.current = current;
    if (following && current && !ended) {
      void centre(current);
    }
  }, [current]);
  const goToCurrent = async () => {
    setFollowing(true);
    onFollow();
    if (!current) {
      return;
    }
    await centre(current);
    // The card in view, also when the canvas is taller than the panel.
    cardIn(box.current, current)?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  };
  return (
    <>
      <div className="steps-head">
        <h2>Steps</h2>
        {ended ? null : (
          <button className="go-current" disabled={!current} onClick={() => void goToCurrent()}>
            Go to current step
          </button>
        )}
      </div>
      <div className="canvas" ref={box}>
        <ReactFlow
          nodes={nodes}
          edges={edges}
          nodeTypes={NODE_TYPES}
          onNodesChange={onNodesChange}
          onMoveStart={(event) => {
            // Only the operator's own move: a fit the screen makes has no event.
            if (event) {
              setFollowing(false);
            }
          }}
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

/** The run's Add a check action: its main action, or the one beside it. */
function addCheckOf(view: RunView): MainAction | undefined {
  const { main, also } = view.next_step;
  return main?.id === 'add_check' ? main : also?.id === 'add_check' ? also : undefined;
}

/**
 * The parked step's own part. At the contracts gate: the documents, each
 * opened in the editor, and Approve this version, which approves exactly
 * the revision shown; Stop and Abandon are in the run's controls, and there
 * is no Reject (architecture, Human input). At a question: Answer, Back and Skip. At
 * an interactive step's pause in the box: its questions, or its proposal to
 * finish (ADR-019).
 */
export function ParkPanel({ view, main, pending, send, host, done }: { view: RunView; main?: MainAction; pending: boolean; send: Send; host?: Host; done?: string }) {
  const park = view.park!;
  const answer = view.allowed.find((a) => a.id === 'answer');
  if (park.kind === 'approval' && view.gate) {
    return <GatePanel runId={view.run_id} gate={view.gate} main={main} pending={pending} send={send} host={host} diff={(park.data as { diff?: string } | undefined)?.diff} />;
  }
  if (park.kind === 'form' && answer && isChecksPark(park.data)) {
    // The checks a setup run found (issue 198).
    return <ChecksPanel key={park.data.step} park={park.data} answer={answer} pending={pending} send={send} />;
  }
  if (park.kind === 'form' && answer && isPermissionsPark(park.data)) {
    // The project's permissions, on its first run (J1.8, issue 332).
    return <PermissionsPanel key={park.data.step} park={park.data} answer={answer} pending={pending} send={send} />;
  }
  if (park.kind === 'form' && answer && isAskPark(park.data)) {
    // An interactive step's pause in the box: a new pause starts with empty answers.
    return <AskPanel key={`${park.data.step}-${park.data.n}`} park={park.data} answer={answer} pending={pending} send={send} />;
  }
  if (park.kind === 'form' && answer && park.data) {
    const form = park.data as FormPark;
    // A new question starts with an empty answer.
    return <FormPanel key={form.n} form={form} answer={answer} pending={pending} send={send} done={done} />;
  }
  return null;
}

/** The labels of a finding's decisions, by the action Go gives for each. */
const DECISIONS: [string, string, string][] = [
  ['threat', 'threat', 'Positive threat'],
  ['false_positive', 'false-positive', 'False positive'],
];

/**
 * The review of the secret-scan findings the run waits on, or was set aside
 * on (J3.11, issue 322), in red: each finding by its path and line, never
 * what it matched, with its state; Positive threat and False positive, each
 * the command Go gives, pressed for the finding's decision; and Open file,
 * which opens its line in the editor, or says only the scanned tree holds it.
 * Rescan and resume is the run's main action.
 */
/**
 * The warning a delivery gives before its implementation (issue 68): each
 * acceptance criterion that needs a command the implementer can't execute,
 * with the command and the reason, which the run reports as not confirmed
 * while it goes on; and what kept it from checking them. Nothing when it
 * found none.
 */
export function CriteriaCommandsWarning({ commands }: { commands: CriteriaCommands }) {
  const { criteria, warning } = commands;
  if (criteria.length === 0 && !warning) {
    return null;
  }
  const one = criteria.length === 1;
  return (
    <section className="criteria-commands" aria-label="Criteria the implementer can't verify">
      {criteria.length > 0 ? (
        <>
          <h3>
            {criteria.length} acceptance {one ? 'criterion needs' : 'criteria need'} a command the implementer can't execute
          </h3>
          <p className="quiet">The run goes on without waiting for you, and reports {one ? 'it' : 'them'} as not confirmed.</p>
          <ul className="bullets">
            {criteria.map((c, i) => (
              <li key={i} data-unrunnable={i + 1}>
                <span className="criterion-text">{c.criterion}</span> needs <code>{c.command}</code>: <span className="unrunnable-reason">{c.reason}</span>
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {warning ? <p className="criteria-commands-warning">{warning}</p> : null}
    </section>
  );
}

export function SecretReviewPanel({ runId, review, pending, send, host }: { runId: string; review: SecretReview; pending: boolean; send: Send; host?: Host }) {
  return (
    <section className="secret-review" aria-label={review.title}>
      <h3>{review.title}</h3>
      <p>{review.line}</p>
      <ul className="secret-findings">
        {review.findings.map((f) => (
          <li key={f.place} data-place={f.place} data-state={f.state}>
            <span className="row-main">
              <code>{f.place}</code>
              <span className={`finding-state finding-${f.state}`}>{f.status}</span>
            </span>
            <span className="finding-actions">
              {DECISIONS.map(([id, decision, label]) => {
                const action = f.actions.find((a) => a.id === id);
                return action ? (
                  <button
                    key={id}
                    className={id === 'threat' ? 'danger' : undefined}
                    data-action={id}
                    aria-pressed={f.decision === decision}
                    disabled={pending}
                    onClick={() => send(action.argv)}
                  >
                    {label}
                  </button>
                ) : null;
              })}
              {host ? (
                <button className="open-finding" data-open={f.open} onClick={() => host.openFinding(runId, f.place)}>
                  Open file
                </button>
              ) : null}
            </span>
            {f.open === 'tree' && f.open_note ? <p className="finding-note helper">{f.open_note}</p> : null}
          </li>
        ))}
      </ul>
      <p className="helper">{review.footer}</p>
    </section>
  );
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
            <h4>{title}</h4>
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

/**
 * The pull request whose contract changes the gate approves (J3b.7): the
 * head it would merge, the commits added since the head its readiness
 * approved when that differs, and each document it deletes.
 */
function GatePullRequest({ pr }: { pr: GatePR }) {
  const moved = !!pr.ready_head && pr.ready_head !== pr.head;
  return (
    <div className="gate-pr">
      <p>
        <a href={pr.url}>Pull request #{pr.number}</a>, at head <code>{pr.head}</code>
      </p>
      {moved ? (
        <div className="gate-pr-since">
          <p>
            This head isn't the one its readiness approved, <code>{pr.ready_head}</code>. Commits added since:
          </p>
          <ul className="bullets">
            {(pr.since ?? []).map((c, i) => (
              <li key={i}>
                <code>{c}</code>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {pr.deleted && pr.deleted.length > 0 ? (
        <>
          <h4>Deleted documents</h4>
          <ul className="gate-docs gate-deleted">
            {pr.deleted.map((p) => (
              <li key={p} data-doc={p} data-change="deleted">
                <span className="quiet mono">{p}</span>
                <span className="doc-change-deleted">Deleted</span>
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </div>
  );
}

/** What each explained change does to its step (issue 321). */
const EXPLAINED_CHANGES: Record<string, string> = {
  added: 'New step',
  changed: 'Changed step',
  removed: 'Removed step',
  contract_only: 'Contract only: no direct change for you',
};

/** Where Today comes from, when it isn't the behaviour as built. */
const TODAY_SOURCES: Record<string, string> = {
  contract: "From the current contract: what is built wasn't checked.",
  not_established: "What happens today couldn't be established.",
};

/**
 * What the changes mean for the operator, above the documents (J3b.8,
 * J3b.7, issue 321): each change leads with its issue, linked when Go knows
 * its URL, then its journey and step, Today, After delivery and Why.
 */
function GateExplanation({ entries, line }: { entries: Explained[]; line?: string }) {
  return (
    <div className="gate-explanation">
      {line ? <p className="explained-line">{line}</p> : null}
      {entries.map((e, i) => {
        const issue = `#${e.issue}${e.title ? ` · ${e.title}` : ''}`;
        const source = TODAY_SOURCES[e.today_source];
        return (
          <article key={i} className="explained" data-issue={e.issue} data-change={e.change}>
            <h4>{e.url ? <a href={e.url}>{issue}</a> : issue}</h4>
            <p className="explained-where helper">{[e.journey, e.step, EXPLAINED_CHANGES[e.change] ?? e.change].filter((s) => s).join(' · ')}</p>
            <dl>
              <dt>Today</dt>
              <dd className="explained-today">
                {e.today}
                {source ? <span className="explained-source helper">{source}</span> : null}
              </dd>
              <dt>After delivery</dt>
              <dd className="explained-after">{e.after}</dd>
              <dt>Why</dt>
              <dd className="explained-why">{e.why}</dd>
            </dl>
          </article>
        );
      })}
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
              {host && d.open !== 'none' ? (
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
      {gate.explanation && gate.explanation.length > 0 ? <GateExplanation entries={gate.explanation} line={gate.explanation_line} /> : null}
      {gate.pr ? <GatePullRequest pr={gate.pr} /> : null}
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

/** The run display statuses that can produce no more output. */
const ENDED = ['completed', 'abandoned'];

/**
 * What the run produced (J10.3): its pull request, its skill's handoff or
 * answer, what it published on GitHub, the contract documents it approved,
 * the run its approval continued, a setup run's contracts and next actions.
 * Go says whether there is any (issue 190); "no output yet" only while the run
 * can still produce some.
 */
/**
 * Record the outcome of a criterion not confirmed (J3.10): confirmed or not
 * met, with an optional note, as `prodcaptain criteria <run> <n> <outcome>
 * --note=<text>` records it.
 */
function RecordOutcome({ runId, criterion, send }: { runId: string; criterion: UnconfirmedCriterion; send: Send }) {
  const [note, setNote] = useState('');
  const record = (outcome: 'confirmed' | 'not-met') => {
    const params: Record<string, string> = note.trim() ? { note: note.trim() } : {};
    send(['criteria', runId, String(criterion.n), outcome], params);
  };
  return (
    <span className="record-outcome" data-record={criterion.n}>
      {' '}
      <input type="text" aria-label={`Note on criterion ${criterion.n}`} placeholder="Note (optional)" value={note} onChange={(e) => setNote(e.target.value)} />{' '}
      <button data-outcome="confirmed" onClick={() => record('confirmed')}>
        Confirmed
      </button>{' '}
      <button data-outcome="not-met" onClick={() => record('not-met')}>
        Not met
      </button>
    </span>
  );
}

function Output({ view, host, send, onAddCheck }: { view: RunView; host: Host; send: Send; onAddCheck: (m: MainAction) => void }) {
  const { summary, next_actions: next, contracts, publication, approved, continued, milestone } = view;
  const { handoff, answer, pr } = summary ?? {};
  const navigate = host.navigate;
  const has = view.has_output ?? !!(handoff || answer || pr || next?.length || contracts || publication || approved || continued || milestone);
  if (!has) {
    return ENDED.includes(view.display_status) ? (
      <p className="quiet run-output-empty">This run produced no output.</p>
    ) : (
      <p className="quiet run-output-empty">The run has no output yet.</p>
    );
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
      {view.checks?.length ? (
        <>
          <h3>Checks</h3>
          <ul className="run-checks">
            {view.checks.map((c) => (
              <li key={c.id} data-check={c.id}>
                <strong className="mono">{c.id}</strong> <span className="pill">{c.status}</span>
                {c.skipped ? <span className={c.skipped.known && c.skipped.tests.length === 0 ? 'quiet' : 'skipped'}> {skippedText(c.skipped)}</span> : null}
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {view.criteria?.length ? (
        <>
          <h3>Criteria not confirmed</h3>
          <ul className="run-criteria">
            {view.criteria.map((c) => (
              <li key={c.n} data-criterion={c.n} className={c.outcome === null ? 'skipped' : undefined}>
                <span className="criterion-text">{criterionText(c)}</span>
                {c.outcome === null ? <RecordOutcome runId={view.run_id} criterion={c} send={send} /> : null}
              </li>
            ))}
          </ul>
          {view.criteria.some((c) => c.outcome === null) ? (
            <p className="quiet">
              Record each outcome here, or with <code>prodcaptain criteria {view.run_id} &lt;n&gt; confirmed|not-met</code>. ProdCaptain posts it on the issue, and
              closes the issue once every criterion is confirmed. An outcome is your input, never an approval.
            </p>
          ) : null}
        </>
      ) : null}
      {answer ? (
        <>
          <p>
            <code>{answer.path}</code>
          </p>
          <pre>{JSON.stringify(answer.document, null, 2)}</pre>
        </>
      ) : null}
      {publication ? <Published publication={publication} ended={ENDED.includes(view.display_status)} /> : null}
      {approved ? (
        <>
          <h3>Approved documents</h3>
          <ul className="approved-docs">
            {approved.map((d) => (
              <li key={d.path} data-path={d.path}>
                <strong className="mono">{d.path}</strong> <span className="quiet">{d.role}</span> <span className="pill">{d.changed ? 'Changed' : 'Unchanged'}</span>
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {continued ? (
        <p className="continued" data-continued={continued.continued}>
          {continued.line}{' '}
          {continued.for ? (
            <button className="open-continued" onClick={() => navigate({ screen: 'run', runId: continued.for })}>
              Open run {continued.for}
            </button>
          ) : null}
        </p>
      ) : null}
      {contracts ? <RunContracts contracts={contracts} /> : null}
      {milestone ? <Milestone milestone={milestone} navigate={navigate} /> : null}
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
                {a.id === 'add_check' ? (
                  // The setup ended with no required check (issue 198).
                  <button className="add-check" onClick={() => onAddCheck({ id: 'add_check', label: a.label, short: a.label, argv: ['profile', 'add-check'], check: a.check })}>
                    {a.label}
                  </button>
                ) : a.worktree ? (
                  <button onClick={() => host.openProject(a.worktree!, startThere(a.workflow, a.values))}>Open project {a.project}</button>
                ) : a.workflow === 'approve-contracts' && a.values.pr ? (
                  // Approve and merge (J3b.7): the run's gate shows the pull request's contract changes.
                  <button className="approve-merge" onClick={() => send(['run', 'approve-contracts'], a.values)}>
                    {a.label}
                  </button>
                ) : a.workflow === 'save-contracts' ? (
                  // Hidden from Start a run: one confirmation opens the pull request (issue 191).
                  <button onClick={() => send(['run', 'save-contracts'], a.values)}>{a.label}</button>
                ) : a.workflow === 'promote-milestone' ? (
                  // Promote RC to the base branch (J3b.11, issue 324): hidden from Start a run.
                  <>
                    <button className="promote-rc" onClick={() => send(['run', 'promote-milestone'], a.values)}>
                      {a.label}
                    </button>
                    {a.url ? <a href={a.url}>View pull request</a> : null}
                  </>
                ) : !a.workflow ? (
                  a.url ? (
                    <a href={a.url}>View pull request</a>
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

/** A milestone issue's states in plain words (J3b). */
const MILESTONE_STATES: Record<string, string> = {
  delivering: 'Being delivered',
  ready: 'Ready to merge',
  merged: 'Merged',
  closed: 'Closed with its report',
  skipped: 'Skipped',
  set_aside: 'Set aside',
  waiting_approval: 'Waits for approval',
};

/** The report's results in plain words (J3b.5). */
const REPORT_RESULTS: Record<string, string> = {
  ready: 'Ready',
  contract_approval: 'Will need a contract approval',
  unclear: 'Unclear',
  hidden_dependency: 'Seems to depend on another issue',
};

/** The round's state in plain words (J3b.8). */
function roundState(round: MilestoneRound): string {
  if (round.merged) return 'Approved and merged';
  if (round.approved && round.docs.length === 0) return 'Approved, with no contract change';
  if (round.approved) return 'Approved, not merged yet';
  return 'Waits for your approval';
}

/**
 * A milestone run's round (J3b.8, issue 276): none, and why; or its state,
 * its issues, the documents it changed with their parts to be filled in
 * later, its pull request, and a warning for each issue whose contract
 * changes it merged that the run didn't deliver. The approval itself is the
 * contracts gate's, which the run's main action opens.
 */
function Round({ round }: { round: MilestoneRound }) {
  if (!round.needed) {
    return (
      <>
        <h3>Contract changes before the first issue</h3>
        <p className="quiet milestone-round-none">None: {round.why}</p>
      </>
    );
  }
  const undelivered = round.undelivered ?? [];
  const noChange = round.no_change ?? [];
  const byHand = round.by_hand ?? [];
  return (
    <>
      <h3>Contract changes before the first issue</h3>
      <p className="milestone-round-state">
        <span className="pill">{roundState(round)}</span>
        {round.pr ? <a href={round.pr.url}>Pull request #{round.pr.number}</a> : null}
      </p>
      {undelivered.length > 0 ? (
        <p className="warning milestone-round-undelivered">
          The round merged contract changes for {undelivered.map((u) => `#${u.issue}`).join(', ')}, which{' '}
          {undelivered.length === 1 ? 'was' : 'were'} not delivered: the contracts describe something that isn't built yet.
        </p>
      ) : null}
      <ul className="milestone-round">
        {round.issues.map((i) => (
          <li key={i.issue} data-issue={i.issue}>
            <span className="row-main">
              <strong>
                #{i.issue} {i.title}
              </strong>
              <span className="pill">{REPORT_RESULTS[i.result] ?? i.result}</span>
              {noChange.includes(i.issue) ? <span className="quiet no-change">Needs no contract change</span> : null}
            </span>
          </li>
        ))}
      </ul>
      {byHand.length > 0 ? (
        <>
          <h4>By hand, before delivery</h4>
          <ul className="milestone-round-by-hand">
            {byHand.map((b, k) => (
              <li key={k} data-issue={b.issue} data-answer={b.answer}>
                <span className="row-main">
                  <strong>#{b.issue}</strong>
                  <span className="pill">{b.kind === 'install' ? 'Install' : 'Proof'}</span>
                  <span>{b.what}</span>
                  <span className={b.answer === 'done' ? 'quiet' : 'warning'}>{b.answer === 'done' ? 'Done' : 'Not done yet: the issue waits'}</span>
                </span>
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {round.docs.length > 0 ? (
        <ul className="milestone-round-docs">
          {round.docs.map((d) => (
            <li key={d.path} data-path={d.path}>
              <code>{d.path}</code>
              {d.later.length > 0 ? <span className="quiet"> To be filled in later: {d.later.join(', ')}</span> : null}
            </li>
          ))}
        </ul>
      ) : null}
    </>
  );
}

/**
 * A milestone run's release-candidate branch (J3b.9, J3b.10, issue 324): its
 * name, the link that compares it with the base branch, and its promotion
 * (J3b.11): not yet, its pull request waiting for the operator's merge on
 * GitHub, with the conflict that keeps it from merging, or merged, with the
 * issues it closed, left open and left out. The run's next actions offer
 * Promote RC to the base branch.
 */
function ReleaseCandidate({ rc, promotion }: { rc: NonNullable<MilestoneOutput['rc']>; promotion?: MilestonePromotion }) {
  const state = !promotion?.pr
    ? `Not promoted to ${rc.base} yet`
    : promotion.state === 'merged'
      ? `Promoted to ${rc.base}`
      : promotion.state === 'closed'
        ? 'Promotion closed without a merge'
        : promotion.moved
          ? 'Merged at other revisions: check, then resume'
          : 'Promotion waits for your merge on GitHub';
  return (
    <>
      <h3>Release-candidate branch</h3>
      <p className="milestone-rc">
        <code>{rc.branch}</code> <a href={rc.compare}>Compare with {rc.base}</a> <span className="pill">{state}</span>
        {promotion?.pr ? <a href={promotion.pr.url}>Pull request #{promotion.pr.number}</a> : null}
      </p>
      {promotion?.conflict ? <p className="warning milestone-rc-conflict">{promotion.conflict}</p> : null}
      {promotion?.state === 'merged' && (promotion.closed ?? []).length > 0 ? (
        <p className="quiet milestone-rc-closed">Closed: {(promotion.closed ?? []).map((n) => `#${n}`).join(', ')}</p>
      ) : null}
      {promotion?.state === 'merged'
        ? [...(promotion.left_open ?? []).map((w) => ['open', w] as const), ...(promotion.left_out ?? []).map((w) => ['out', w] as const)].map(([kind, w]) => (
            <p key={`${kind}-${w.issue}`} className="quiet milestone-rc-left" data-issue={w.issue} data-kind={kind}>
              {kind === 'open' ? 'Left open' : 'Left out'}: #{w.issue} {w.title} {w.reason}
            </p>
          ))
        : null}
    </>
  );
}

/**
 * A milestone run's output (J3b): what it warns of, its report on each open
 * issue, its round, each issue it picked, with its state, pull request, reason, saved
 * changes and next action, and each other open issue that waits, with why
 * (issue 203).
 */
function Milestone({ milestone, navigate }: { milestone: MilestoneOutput; navigate: Host['navigate'] }) {
  const { report, issues, warnings } = milestone;
  const waiting = milestone.waiting ?? [];
  return (
    <>
      {milestone.rc ? <ReleaseCandidate rc={milestone.rc} promotion={milestone.promotion} /> : null}
      {warnings.length > 0 ? (
        <ul className="milestone-warnings">
          {warnings.map((w, i) => (
            <li key={i} className="warning">
              {w}
            </li>
          ))}
        </ul>
      ) : null}
      {report ? (
        <>
          <h3>Report on the issues</h3>
          {report.warning ? <p className="quiet report-warning">No report: {report.warning}</p> : null}
          <ul className="milestone-report">
            {report.issues.map((i) => (
              <li key={i.issue} data-issue={i.issue} data-result={i.result}>
                <span className="row-main">
                  <strong>
                    #{i.issue} {i.title}
                  </strong>
                  <span className="pill">{REPORT_RESULTS[i.result] ?? i.result}</span>
                  <span className="quiet">{i.why}</span>
                </span>
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {milestone.round ? <Round round={milestone.round} /> : null}
      {issues.length > 0 ? (
        <>
          <h3>Issues</h3>
          <ul className="milestone-issues">
            {issues.map((i) => (
              <li key={i.issue} data-issue={i.issue} data-state={i.state}>
                <span className="row-main">
                  <strong>
                    #{i.issue} {i.title}
                  </strong>
                  <span className="pill">{MILESTONE_STATES[i.state] ?? i.state}</span>
                  {i.reason ? <span className="quiet">{i.reason}</span> : null}
                  {i.state === 'merged'
                    ? [...(i.filled ?? []).map((p) => [p, 'it only fills in what the round marked to be filled in later']), ...(i.described ?? []).map((p) => [p, 'it only adds lines that describe the issue, under ADR-027'])].map(([p, rule]) => (
                        <span key={p} className="quiet merged-edit" data-path={p}>
                          Merged without a separate approval: <code>{p}</code>, as {rule}
                        </span>
                      ))
                    : null}
                  {i.patch ? (
                    <span className="quiet">
                      Uncommitted changes: <code>{i.patch}</code>
                    </span>
                  ) : null}
                  {i.secrets && i.secrets.length > 0 ? (
                    <span className="milestone-secrets">
                      Secret-scan findings, by place:{' '}
                      {i.secrets.map((s, k) => (
                        <span key={k}>
                          {k > 0 ? ', ' : null}
                          <code>{s.line ? `${s.path}:${s.line}` : s.path}</code>
                        </span>
                      ))}
                    </span>
                  ) : null}
                  {i.next ? (
                    <span className="quiet">
                      Next: <code>{i.next}</code>
                    </span>
                  ) : null}
                </span>
                {i.pr ? <a href={i.pr.url}>Pull request #{i.pr.number}</a> : null}
                {i.child ? (
                  <button className={i.secrets && i.secrets.length > 0 ? 'danger review-secrets' : undefined} onClick={() => navigate({ screen: 'run', runId: i.child })}>
                    {i.secrets && i.secrets.length > 0 ? 'Review secret-scan findings' : 'Open run'}
                  </button>
                ) : null}
              </li>
            ))}
          </ul>
        </>
      ) : null}
      {waiting.length > 0 ? (
        <>
          <h3>Issues that wait</h3>
          <ul className="milestone-waiting">
            {waiting.map((w) => (
              <li key={w.issue} data-issue={w.issue}>
                <span className="row-main">
                  <strong>
                    #{w.issue} {w.title}
                  </strong>
                  <span className="quiet">{w.reason}</span>
                </span>
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </>
  );
}

/** Each issue status in plain words. */
const ISSUE_STATES: Record<string, string> = { created: 'Created', reused: 'Reused', failed: 'Failed', pending: 'Not published' };

/** "1 issue" or "n issues". */
const issues = (n: number) => (n === 1 ? '1 issue' : `${n} issues`);

/**
 * What a run published (issue 190): how many issues were created, reused or
 * failed, each with its number, title and link; the ones still missing; the
 * GitHub Project they are in and the Status they were given; what was created
 * on GitHub, by repository; any warning; and what is left to the operator.
 */
function Published({ publication: p, ended }: { publication: Publication; ended: boolean }) {
  const done = p.issues.filter((i) => i.status === 'created' || i.status === 'reused');
  const missing = p.issues.filter((i) => i.status !== 'created' && i.status !== 'reused');
  const mine = p.issues.filter((i) => i.operator);
  const counts = [`${p.created} created`, `${p.reused} reused`];
  if (p.failed > 0) {
    counts.push(`${p.failed} failed`);
  }
  if (p.pending > 0) {
    counts.push(`${p.pending} not published`);
  }
  const row = (i: PublishedIssue) => (
    <li key={i.item_id} data-item={i.item_id} data-status={i.status}>
      {i.url ? <a href={i.url}>{i.number ? `#${i.number}` : i.url}</a> : <span className="mono">{i.item_id}</span>} <span>{i.title}</span>{' '}
      <span className="pill">{ISSUE_STATES[i.status] ?? i.status}</span>
      {i.operator ? <span className="pill yours"> Yours to do</span> : null} <span className="quiet">{i.repo}</span>
    </li>
  );
  return (
    // A run that only set up GitHub, as onboarding does, drafted no issue: only its setup shows (issue 190).
    <section className="publication" aria-label={p.drafted ? 'Published on GitHub' : 'Set up on GitHub'}>
      {p.drafted ? (
        <>
          <h3>Issues</h3>
          {p.issues.length === 0 ? (
            <p className="quiet">No issue was drafted yet.</p>
          ) : (
            <>
              <p className="publication-counts">
                {issues(done.length)} on GitHub: {counts.join(', ')}.
              </p>
              <ul className="published-issues">{done.map(row)}</ul>
            </>
          )}
          {missing.length > 0 ? (
            <>
              <h3>Still missing</h3>
              <p className="quiet">
                {issues(missing.length)} {missing.length === 1 ? 'is' : 'are'} not on GitHub.
                {ended ? '' : ' Resume the run once the cause is fixed: it publishes only what is missing.'}
              </p>
              <ul className="missing-issues">{missing.map(row)}</ul>
            </>
          ) : null}
          <h3>GitHub Project</h3>
          {p.project ? (
            <p className="publication-project">
              {p.project.url ? <a href={p.project.url}>{`Project ${p.project.number} of ${p.project.owner}`}</a> : `Project ${p.project.number} of ${p.project.owner}`}
              , with the Status <strong>{p.project.status}</strong>.
            </p>
          ) : p.placed === 'skipped' ? (
            <p className="quiet publication-project">None: the profile names no GitHub Project.</p>
          ) : p.kind === 'feature-brief' ? (
            // The direct path publishes one issue, and places none (J2.4).
            <p className="quiet publication-project">None: this path doesn&apos;t place its issue in a Project.</p>
          ) : (
            <p className="quiet publication-project">The issues are not placed in a Project yet.</p>
          )}
        </>
      ) : null}
      {p.set_up ? (
        // Only a step that set up GitHub can say what was missing: the direct path has none (J2.4).
        <>
          <h3>Set up on GitHub</h3>
          {p.setup.length === 0 ? (
            <p className="quiet publication-setup">Nothing: every label, milestone and Status option was there already.</p>
          ) : (
            <ul className="publication-setup">
              {p.setup.map((s) => (
                <li key={s.where} data-where={s.where}>
                  <strong>{s.where}</strong>
                  {(
                    [
                      ['Labels', s.labels],
                      ['Milestones', s.milestones],
                      ['Status options', s.status_options],
                    ] as [string, string[]][]
                  ).map(([name, items]) => (items.length > 0 ? <span key={name}>{` ${name}: ${items.join(', ')}.`}</span> : null))}
                </li>
              ))}
            </ul>
          )}
        </>
      ) : null}
      {p.warnings.length > 0 ? (
        <>
          <h3>Warnings</h3>
          <ul className="bullets publication-warnings">
            {p.warnings.map((w, i) => (
              <li key={i}>{w}</li>
            ))}
          </ul>
        </>
      ) : null}
      {mine.length > 0 ? (
        <>
          <h3>For you to do</h3>
          <ul className="published-yours">{mine.map(row)}</ul>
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
