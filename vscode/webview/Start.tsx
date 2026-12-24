// Start a run (ADR-017): the workflows on the left, and on the right the
// chosen one's form, its Ready to start list and its start button, as
// `prodcaptain home --json` gives them. Go evaluates every prerequisite, names
// the start button (Start, or the fix it waits for) and lists the values
// each workflow takes; this draws them, and sends only the run action Go
// allows (P22). It replaces the launch form; the navigation's Workflows opens it.
// In a multi-root workspace, a setup workflow's form also asks which folder it
// sets up; the shim runs it there only if it is one of the workspace's.
import { useContext, useEffect, useState } from 'react';
import type { Navigate } from './Journeys';
import type { HomeView, ReadinessItem, Route, Workflow } from './protocol';
import { Drafts, Mark, ParamsForm, Send, SetupProblem, usePending } from './parts';

export function StartRun(props: { view: HomeView; route: Route; folders: string[]; send: Send; navigate: Navigate }) {
  const { view, route, folders, send: post, navigate } = props;
  const [pending, send] = usePending(post);
  const flows = view.workflows;
  const [chosen, setChosen] = useState(() => (flows.some((w) => w.name === route.workflow) ? route.workflow : flows[0]?.name));
  const flow = flows.find((w) => w.name === chosen);
  // A hand-off to a workflow this build doesn't ship says so, and prefills nothing.
  const missing = route.workflow !== undefined && !flows.some((w) => w.name === route.workflow) ? route.workflow : undefined;
  return (
    <div className="start">
      <header className="page-header">
        <div>
          <h1>Start a run</h1>
          <p className="subtitle">Choose what ProdCaptain should do. It checks everything it needs before it starts.</p>
        </div>
        <button onClick={() => navigate({ screen: 'home' })}>Back to Home</button>
      </header>
      <div className="page">
        {flows.length === 0 ? (
          <SetupProblem title="No workflow to start" line="This build of prodcaptain ships no workflow you can start here." />
        ) : (
          <>
            {missing ? (
              <SetupProblem title={`No ${missing} workflow`} line={`This build of prodcaptain ships no ${missing} workflow. Install a build that ships it, or choose another workflow.`} />
            ) : null}
            <div className="start-run">
              <div className="workflow-list" role="list" aria-label="Workflows">
                {flows.map((w) => (
                  <button
                    key={w.name}
                    role="listitem"
                    className="workflow-pick"
                    data-workflow={w.name}
                    aria-current={w.name === chosen}
                    onClick={() => setChosen(w.name)}
                  >
                    <span className="row-main">
                      <strong>{w.title}</strong>
                      <span className="quiet">{w.summary}</span>
                    </span>
                    {w.ready ? null : <span className="pill pill-stopped not-ready">{w.not_ready}</span>}
                  </button>
                ))}
              </div>
              {flow ? (
                <WorkflowForm
                  key={flow.name}
                  flow={flow}
                  folders={folders}
                  pending={pending}
                  send={send}
                  // A hand-off with no values prefills nothing, so it leaves the draft in place.
                  initial={flow.name === route.workflow && route.values && Object.keys(route.values).length > 0 ? route.values : undefined}
                />
              ) : null}
            </div>
          </>
        )}
      </div>
    </div>
  );
}

/**
 * The chosen workflow: its values, Ready to start, and the start button. The
 * button starts the run only when Go says the workflow is ready and allows
 * the run action; otherwise it names the first fix, which its item's own
 * button, when Go lists one, carries out.
 */
function WorkflowForm({
  flow,
  folders,
  pending,
  send,
  initial,
}: {
  flow: Workflow;
  folders: string[];
  pending: boolean;
  send: Send;
  initial?: Record<string, string>;
}) {
  const run = flow.actions.find((a) => a.id === 'run');
  const ready = flow.ready && !!run;
  const asksFolder = !!flow.setup && folders.length > 1;
  const [folder, setFolder] = useState(folders[0] ?? '');
  // A hand-off prefills the form the first time it opens with it. Every
  // other time, as after another screen, another workflow or a reload of
  // the hidden panel, the form opens with what was typed here (issue 189).
  const drafts = useContext(Drafts);
  const handoff = initial ? JSON.stringify(initial) : undefined;
  const [start] = useState(() => (handoff !== undefined && drafts.applied(flow.name) !== handoff ? initial : drafts.get(flow.name)));
  useEffect(() => {
    if (handoff !== undefined) {
      drafts.apply(flow.name, handoff);
    }
    // Once, as the form opens.
  }, []);
  return (
    <section className="card workflow-form" data-workflow={flow.name} aria-label={flow.title}>
      <h2>{flow.title}</h2>
      <p className="quiet">{flow.summary}</p>
      <p className="helper">
        Runs <code>{flow.name}</code>
      </p>
      <Readiness items={flow.readiness} send={send} pending={pending} />
      {asksFolder ? (
        <div className="field param folder">
          <label className="field-label" htmlFor="setup-folder">
            Folder <span className="quiet">required</span>
          </label>
          <div className="field-row">
            <select id="setup-folder" name="folder" value={folder} onChange={(e) => setFolder(e.target.value)}>
              {folders.map((f) => (
                <option key={f} value={f}>
                  {f}
                </option>
              ))}
            </select>
          </div>
          <p className="helper">This workspace has several folders: choose the one to set up.</p>
        </div>
      ) : null}
      {run ? (
        <ParamsForm
          params={run.params ?? []}
          action="run"
          className="start-run-button"
          label={flow.start}
          disabled={!ready || pending}
          helper={ready ? 'The run opens on its own screen as soon as it starts.' : undefined}
          initial={start}
          onChange={(values) => drafts.set(flow.name, values)}
          onSubmit={(values) => send(run.argv, values, asksFolder ? folder : undefined)}
        />
      ) : (
        <button className="primary wide start-run-button" disabled>
          {flow.start}
        </button>
      )}
    </section>
  );
}

/** Ready to start: each prerequisite in plain words, and the fix of each one that fails. */
function Readiness({ items, send, pending }: { items: ReadinessItem[]; send: Send; pending: boolean }) {
  return (
    <div className="readiness">
      <h3>Ready to start</h3>
      <ul className="ready-list">
        {items.map((r) => (
          <li key={r.id} data-check={r.id} data-status={r.status}>
            <Mark status={r.status} />
            <span className="row-main">
              <span>{r.label}</span>
              {r.status === 'ok'
                ? null
                : r.problems.map((p, i) => (
                    <span key={i} className="ready-problem">
                      <span className="helper">
                        {p.message}. Fix: {p.fix}
                      </span>
                      {p.action ? (
                        <button className="fix-action" disabled={pending} onClick={() => send(p.action!)}>
                          {p.label ?? 'Fix it'}
                        </button>
                      ) : null}
                    </span>
                  ))}
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}
