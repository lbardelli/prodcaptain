// Home: the project, its runs' progress, the newer-release warning, the user
// journeys, the Design and Backlog part, and one card per workflow with its
// prerequisites, all as `prodcaptain home --json` gives them. Go evaluates every
// prerequisite and decides whether a workflow can run: a card offers Run only
// when its view model lists the run action.
import { JourneysPart, Navigate } from './Journeys';
import type { Action, HomeView, Stage, Workflow } from './protocol';
import { Check, ParamsForm, ProblemItem, Send, usePending } from './parts';

export function Home({ view, send, navigate }: { view: HomeView; send: Send; navigate: Navigate }) {
  const cards = view.design_backlog.cards;
  return (
    <div className="home">
      <section className="project">
        <h2>Project</h2>
        {view.project ? (
          <dl>
            <dt>ID</dt>
            <dd>{view.project.id}</dd>
            {view.project.repo ? (
              <>
                <dt>Repository</dt>
                <dd>{view.project.repo}</dd>
              </>
            ) : null}
            {view.project.base_branch ? (
              <>
                <dt>Base branch</dt>
                <dd>{view.project.base_branch}</dd>
              </>
            ) : null}
            <dt>Checkout</dt>
            <dd>{view.project.worktree}</dd>
          </dl>
        ) : (
          <ul className="problems">{view.setup ? <ProblemItem problem={view.setup} send={send} /> : null}</ul>
        )}
      </section>
      {view.newer_release.status !== 'ok' ? (
        <section className="newer-release">
          <ul className="checks">
            <Check check={view.newer_release} send={send} />
          </ul>
        </section>
      ) : null}
      <Progress progress={view.progress} />
      <JourneysPart journeys={view.journeys} navigate={navigate} />
      <DesignBacklog view={view} send={send} />
      <section className="workflows">
        <h2>Workflows</h2>
        {view.workflows
          .filter((w) => !cards.includes(w.name))
          .map((w) => (
            <WorkflowCard key={w.name} workflow={w} send={send} />
          ))}
      </section>
    </div>
  );
}

/** A workflow's card: its prerequisites, and its launch form. */
export function WorkflowCard({ workflow: w, send }: { workflow: Workflow; send: Send }) {
  return (
    <div className={`workflow ${w.ready ? 'ready' : 'not-ready'}`} data-workflow={w.name}>
      <h3>{w.name}</h3>
      {w.description ? <p>{w.description}</p> : null}
      <ul className="checks">
        {w.checks.map((c) => (
          <Check key={c.id} check={c} send={send} />
        ))}
      </ul>
      <RunForm name={w.name} run={w.actions.find((a) => a.id === 'run')} send={send} />
    </div>
  );
}

/**
 * The Design and Backlog part: the design and backlog runs by status, the
 * backlog runs' plan items by publication status, and the cards of the
 * workflows Go names for it, Feature intake and Plan to issues.
 */
function DesignBacklog({ view, send }: { view: HomeView; send: Send }) {
  const d = view.design_backlog;
  const issues = Object.keys(d.issues).sort();
  return (
    <section className="design-backlog">
      <h2>Design and backlog</h2>
      <dl>
        <dt>Design</dt>
        <dd data-stage="design">{stageText(d.design)}</dd>
        <dt>Backlog</dt>
        <dd data-stage="backlog">{stageText(d.backlog)}</dd>
        <dt>Plan items, by publication status</dt>
        <dd data-stage="issues">{issues.length > 0 ? issues.map((s) => `${d.issues[s]} ${s}`).join(', ') : 'none yet'}</dd>
      </dl>
      {d.cards.map((name) => {
        const w = view.workflows.find((x) => x.name === name);
        return w ? <WorkflowCard key={name} workflow={w} send={send} /> : null;
      })}
    </section>
  );
}

function stageText(s: Stage): string {
  const statuses = Object.keys(s.by_status).sort();
  const runs = `${s.runs} ${s.runs === 1 ? 'run' : 'runs'}`;
  return (statuses.length > 0 ? `${runs}: ${statuses.map((x) => `${s.by_status[x]} ${x}`).join(', ')}` : runs) + ` of ${s.workflows.join(', ')}`;
}

/** The project's runs, by status and by workflow, as Go counts them. */
function Progress({ progress }: { progress: HomeView['progress'] }) {
  const statuses = Object.keys(progress.by_status).sort();
  const workflows = Object.keys(progress.by_workflow).sort();
  return (
    <section className="progress">
      <h2>Progress</h2>
      <p>
        {progress.runs} {progress.runs === 1 ? 'run' : 'runs'}
        {statuses.length > 0 ? ': ' + statuses.map((s) => `${progress.by_status[s]} ${s}`).join(', ') : ''}
      </p>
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
 * A workflow's launch form: a field for each parameter the run action asks
 * for, and a button that sends the action's argv with the values given.
 * Without a run action the button is disabled: the ✗ prerequisites above say
 * why.
 */
function RunForm({ name, run, send: post }: { name: string; run: Action | undefined; send: Send }) {
  const [pending, send] = usePending(post);
  if (!run) {
    return (
      <button className="run" disabled title={`ProdCaptain offers no run of ${name} now`}>
        Run
      </button>
    );
  }
  return <ParamsForm params={run.params ?? []} action={run.id} label="Run" className="run" disabled={pending} onSubmit={(values) => send(run.argv, values)} />;
}
