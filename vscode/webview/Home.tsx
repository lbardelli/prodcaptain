// Home (ADR-017): what waits for the operator, the runs in progress, the
// workflows to start, and the journeys' drift, all as `prodcaptain home --json`
// gives them. Go chose each run's display status, sentence and main action,
// and evaluated every prerequisite; this only draws them. The project and
// its progress, the newer-release warning (with Dismiss, as Go offers it,
// until its words change), the Design and Backlog part and the Docs part
// stay here too; the journeys are on Journeys, and each workflow's form on
// Start a run. In a folder no profile names, Home offers only the setup
// problem, with its fix, and the two setup cards: New project and Onboard
// existing project (J1.1).
import { useState } from 'react';
import type { Navigate } from './Journeys';
import type { HomeView, MainAction, RunRow, Stage, StartRoute, Workflow } from './protocol';
import { Check, contractsMain, ProblemItem, SetupProblem, Send, ToneIcon, usePending } from './parts';
import { AddCheckForm } from './Checks';

export function Home({ view, send: post, navigate, openProject }: { view: HomeView; send: Send; navigate: Navigate; openProject?: (worktree: string, start?: StartRoute) => void }) {
  const [pending, send] = usePending(post);
  const project = view.project;
  return (
    <div className="home">
      <header className="page-header">
        <div>
          <h1>Home</h1>
          <p className="subtitle">
            {project
              ? [project.repo, project.base_branch ? `base branch ${project.base_branch}` : undefined].filter(Boolean).join(', ') || project.id
              : 'No project in this folder'}
          </p>
        </div>
        <div className="row-actions">
          {project ? (
            // The project's setup, inside Settings (J1.7, issue 350).
            <button className="review-setup" onClick={() => navigate({ screen: 'settings', view: 'setup' })}>
              Review setup
            </button>
          ) : null}
          <button className="primary start-a-run" onClick={() => navigate({ screen: 'start' })}>
            Start a run
          </button>
        </div>
      </header>
      <div className="page">
        {!project && view.setup ? (
          <SetupProblem title="ProdCaptain has no project for this folder">
            <ul className="problems">
              <ProblemItem problem={view.setup} send={send} />
            </ul>
          </SetupProblem>
        ) : null}
        {view.newer_release.status !== 'ok' && !view.newer_release_dismissed ? (
          <section className="card setup-problem newer-release">
            <div className="card-head">
              <h3>A newer agent CLI is out</h3>
              {view.newer_release_dismiss ? (
                <button className="dismiss" disabled={pending} onClick={() => send(view.newer_release_dismiss!.argv)}>
                  Dismiss
                </button>
              ) : null}
            </div>
            <ul className="checks">
              <Check check={view.newer_release} send={send} />
            </ul>
          </section>
        ) : null}
        {project ? <ProjectHome view={view} pending={pending} send={send} navigate={navigate} openProject={openProject} /> : <SetUp view={view} pending={pending} send={send} navigate={navigate} />}
      </div>
    </div>
  );
}

/** Home for the folder's project: its runs, its workflows, the journeys' drift and its progress. */
function ProjectHome({ view, pending, send, navigate, openProject }: { view: HomeView; pending: boolean; send: Send; navigate: Navigate; openProject?: (worktree: string, start?: StartRoute) => void }) {
  return (
    <>
      <RunSections view={view} pending={pending} send={send} navigate={navigate} />
      <section className="section start-something">
        <h2>Start something</h2>
        <div className="workflow-grid">
          {view.workflows.map((w) => (
            <WorkflowCard key={w.name} flow={w} navigate={navigate} />
          ))}
        </div>
      </section>
      {view.contracts && view.contracts.mapped === false ? (
        // No contract document is mapped: never "all approved" (issue 182).
        <section className="section card contracts-unmapped">
          <p className="row-main">
            <span>
              <strong>No contract documents are mapped</strong> <span className="quiet">{view.contracts.line}</span>
            </span>
          </p>
          {view.contracts.main ? (
            <button className="primary main-action" data-main={view.contracts.main.id} onClick={() => contractsMain(view.contracts!.main, send, navigate, openProject)}>
              {view.contracts.main.label}
            </button>
          ) : null}
        </section>
      ) : view.contracts && view.contracts.need > 0 ? (
        <section className="section card contracts-need">
          <p className="row-main">
            <span>
              <strong>
                {view.contracts.need} contract {view.contracts.need === 1 ? 'document needs' : 'documents need'} approval
              </strong>{' '}
              <span className="quiet">{view.contracts.line}</span>
            </span>
          </p>
          <button className="open-contracts" onClick={() => navigate({ screen: 'contracts' })}>
            Open Contracts
          </button>
        </section>
      ) : null}
      {view.journey_drift ? (
        <section className="section card drift">
          <p className="row-main">
            <span>
              <strong>{view.journey_drift.headline}</strong> <span className="quiet">{view.journey_drift.line}</span>
            </span>
          </p>
          <button className="open-journeys" onClick={() => navigate({ screen: 'journeys' })}>
            Open journeys
          </button>
        </section>
      ) : null}
      <Progress view={view} />
      <DesignBacklog view={view} navigate={navigate} />
      <DocsProgress view={view} navigate={navigate} />
    </>
  );
}

/** The runs Home lists: those waiting for the operator, and those in progress. */
function RunSections({ view, pending, send, navigate }: { view: HomeView; pending: boolean; send: Send; navigate: Navigate }) {
  return (
    <>
      <section className="section waiting">
        <h2>Waiting for you</h2>
        {view.runs.waiting.length > 0 ? (
          <ul className="list-card">
            {view.runs.waiting.map((r) => (
              <RunItem key={r.run_id} row={r} pending={pending} send={send} navigate={navigate} />
            ))}
          </ul>
        ) : (
          <p className="quiet nothing-waiting">Nothing is waiting for you.</p>
        )}
      </section>
      <section className="section in-progress">
        <h2>In progress</h2>
        {view.runs.in_progress.length > 0 ? (
          <ul className="list-card">
            {view.runs.in_progress.map((r) => (
              <RunItem key={r.run_id} row={r} pending={pending} send={send} navigate={navigate} />
            ))}
          </ul>
        ) : (
          <p className="quiet">No run is in progress.</p>
        )}
      </section>
    </>
  );
}

/**
 * Home's setup cards while no profile names the folder: each opens its form on
 * Start a run (J1.1). A setup run started here that stopped before its profile
 * was written is listed above them, with its actions (J8.1, J5.7).
 */
function SetUp({ view, pending, send, navigate }: { view: HomeView; pending: boolean; send: Send; navigate: Navigate }) {
  const hasRuns = view.runs.waiting.length + view.runs.in_progress.length > 0;
  return (
    <>
      {hasRuns ? <RunSections view={view} pending={pending} send={send} navigate={navigate} /> : null}
      <section className="section set-up">
        <h2>Set up this folder</h2>
        <p className="quiet">Start a new project here, or bring in the project this folder already holds.</p>
        <div className="workflow-grid">
          {view.workflows
            .filter((w) => w.setup)
            .map((w) => (
              <WorkflowCard key={w.name} flow={w} navigate={navigate} />
            ))}
        </div>
      </section>
    </>
  );
}

/** A workflow's card: its title and name, and the button that opens its form on Start a run. */
function WorkflowCard({ flow: w, navigate }: { flow: Workflow; navigate: Navigate }) {
  return (
    <div className="card workflow-card" data-workflow={w.name}>
      <div className="row-main">
        <h3>{w.title}</h3>
        <code className="quiet">{w.name}</code>
      </div>
      <button className="start" onClick={() => navigate({ screen: 'start', workflow: w.name })}>
        {w.start}
      </button>
    </div>
  );
}

/**
 * One run on Home: its icon, name and ID, Go's sentence, and its buttons:
 * the main action, then Open, which also shows a running run's Stop.
 */
function RunItem({ row, pending, send, navigate }: { row: RunRow; pending: boolean; send: Send; navigate: Navigate }) {
  const open = () => navigate({ screen: row.workflow === 'journey-builder' && row.display_status === 'waiting' ? 'journeys' : 'run', runId: row.run_id });
  const main = row.next_step.main;
  const inline = row.inline ? row.actions.find((a) => a.id === row.inline) : undefined;
  // Add a check's form, under the run, once its button is pressed: the main
  // action, or the one beside a review (J1.4, issue 198).
  const [adding, setAdding] = useState<MainAction>();
  const also = row.display_status === 'waiting' && row.next_step.also?.id === 'add_check' ? row.next_step.also : undefined;
  return (
    <li data-run={row.run_id} data-display={row.display_status}>
      <ToneIcon tone={row.next_step.tone} />
      <div className="row-main">
        <p>
          <strong>{row.title}</strong> <span className="quiet mono">{row.run_id}</span>
        </p>
        <p className="quiet">{row.next_step.headline}. {row.next_step.line}</p>
      </div>
      <div className="row-actions">
        {also ? (
          <button className="also-action" data-also={also.id} onClick={() => setAdding(also)}>
            {also.label}
          </button>
        ) : null}
        {(row.display_status === 'waiting' || row.waiting) && main ? <MainButton row={row} pending={pending} send={send} open={open} navigate={navigate} onAddCheck={() => setAdding(main)} /> : null}
        {row.display_status !== 'waiting' && !row.waiting && inline ? (
          <button className={`action-${inline.id}`} data-action={inline.id} disabled={pending} onClick={() => send(inline.argv)}>
            {inline.id === 'stop' ? 'Stop' : main?.id === inline.id ? main.label : inline.id}
          </button>
        ) : null}
        <button className="open-run" onClick={open}>
          {row.open}
        </button>
      </div>
      {adding ? <AddCheckForm main={adding} pending={pending} send={send} onDone={() => setAdding(undefined)} /> : null}
    </li>
  );
}

/**
 * A run's main action from a list: a command the run allows runs here; a
 * place on the Run screen (the documents, the question, the output) opens
 * the run there.
 */
export function MainButton({ row, pending, send, open, navigate, onAddCheck }: { row: RunRow; pending: boolean; send: Send; open: () => void; navigate: Navigate; onAddCheck?: () => void }) {
  const main = row.next_step.main!;
  const action = row.actions.find((a) => a.id === main.id);
  // A run blocked for want of a required check: Add a check opens its form
  // here, or the run's screen, which has it (J1.4, issue 198).
  if (main.id === 'add_check') {
    return (
      <button className="primary main-action" data-main={main.id} onClick={onAddCheck ?? open}>
        {main.label}
      </button>
    );
  }
  // A completed run with criteria not confirmed: Record outcomes opens its
  // screen on them (J5.7, issue 289).
  if (main.id === 'record_outcomes') {
    return (
      <button className="primary main-action" data-main={main.id} onClick={() => navigate({ screen: 'run', runId: row.run_id, form: 'record_outcomes' })}>
        {main.label}
      </button>
    );
  }
  // A run blocked on contract approvals: Review and approve n documents, or
  // the gate of the run that already approves them (J11.3); a delivery
  // pending on a requirement: the setup view at its question (J5.7, issue 350).
  if (main.argv || main.id === 'open_gate' || main.id === 'answer_setup') {
    return (
      <button className="primary main-action" data-main={main.id} disabled={!!main.argv && pending} onClick={() => contractsMain(main, send, navigate)}>
        {main.label}
      </button>
    );
  }
  if (main.url) {
    return (
      <a className="button primary main-action" data-main={main.id} href={main.url}>
        {main.label}
      </a>
    );
  }
  // Removing a stale registration asks once more, on the run's screen (J5.10, issue 319).
  const runs = main.id === 'remove_stale' ? undefined : action;
  return (
    <button className="primary main-action" data-main={main.id} disabled={!!runs && pending} onClick={() => (runs ? send(runs.argv) : open())}>
      {main.label}
    </button>
  );
}

/** The project's runs, by status and by workflow, as Go counts them. */
function Progress({ view }: { view: HomeView }) {
  const progress = view.progress;
  const statuses = Object.keys(progress.by_status).sort();
  const workflows = Object.keys(progress.by_workflow).sort();
  return (
    <section className="section progress">
      <h2>Progress</h2>
      <p>
        {progress.runs} {progress.runs === 1 ? 'run' : 'runs'}
        {statuses.length > 0 ? ': ' + statuses.map((s) => `${progress.by_status[s]} ${s}`).join(', ') : ''}
      </p>
      {view.project ? <p className="helper">Checkout {view.project.worktree}</p> : null}
      {workflows.length > 0 ? (
        <table>
          <thead>
            <tr>
              <th>Workflow</th>
              <th>Runs</th>
            </tr>
          </thead>
          <tbody>
            {workflows.map((w) => {
              const by = progress.by_workflow[w];
              return (
                <tr key={w}>
                  <td>{w}</td>
                  <td>
                    {Object.keys(by)
                      .sort()
                      .map((s) => `${by[s]} ${s}`)
                      .join(', ')}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      ) : null}
    </section>
  );
}

/**
 * The Design and Backlog part: the design and backlog runs by status, the
 * backlog runs' plan items by publication status, and its workflows, each
 * opening Start a run on it.
 */
function DesignBacklog({ view, navigate }: { view: HomeView; navigate: Navigate }) {
  const d = view.design_backlog;
  const issues = Object.keys(d.issues).sort();
  const cards = d.cards.flatMap((name) => view.workflows.find((w) => w.name === name) ?? []);
  return (
    <section className="section design-backlog">
      <h2>Design and backlog</h2>
      <dl>
        <dt>Design</dt>
        <dd data-stage="design">{stageText(d.design)}</dd>
        <dt>Backlog</dt>
        <dd data-stage="backlog">{stageText(d.backlog)}</dd>
        <dt>Plan items, by publication status</dt>
        <dd data-stage="issues">{issues.length > 0 ? issues.map((s) => `${d.issues[s]} ${s}`).join(', ') : 'none yet'}</dd>
      </dl>
      {cards.length > 0 ? (
        <div className="row-actions design-backlog-starts">
          {cards.map((w) => (
            <button key={w.name} className="start" data-workflow={w.name} onClick={() => navigate({ screen: 'start', workflow: w.name })}>
              {w.title}
            </button>
          ))}
        </div>
      ) : null}
    </section>
  );
}

/**
 * The Docs progress (J6): the open documentation issues, the date of the
 * last completed doc triage, which runs only when the operator starts it
 * (D2), and its workflow, opening Start a run on it.
 */
function DocsProgress({ view, navigate }: { view: HomeView; navigate: Navigate }) {
  const d = view.docs;
  if (!d) {
    return null;
  }
  const cards = d.cards.flatMap((name) => view.workflows.find((w) => w.name === name) ?? []);
  const label = d.label ? `Open issues labelled ${d.label}` : 'Open documentation issues';
  return (
    <section className="section docs-progress">
      <h2>Docs</h2>
      <dl>
        <dt>{label}</dt>
        <dd data-docs="issues">{d.open_issues === null ? `unknown: ${d.problem ?? ''}` : String(d.open_issues)}</dd>
        <dt>Last doc triage</dt>
        <dd data-docs="last-triage">{d.last_triage}</dd>
      </dl>
      {cards.length > 0 ? (
        <div className="row-actions docs-starts">
          {cards.map((w) => (
            <button key={w.name} className="start" data-workflow={w.name} onClick={() => navigate({ screen: 'start', workflow: w.name })}>
              {w.title}
            </button>
          ))}
        </div>
      ) : null}
    </section>
  );
}

function stageText(s: Stage): string {
  const statuses = Object.keys(s.by_status).sort();
  const runs = `${s.runs} ${s.runs === 1 ? 'run' : 'runs'}`;
  return (statuses.length > 0 ? `${runs}: ${statuses.map((x) => `${s.by_status[x]} ${x}`).join(', ')}` : runs) + ` of ${s.workflows.join(', ')}`;
}
