// Home: the project, its runs' progress, the newer-release warning, and one
// card per workflow with its prerequisites, all as `prodcaptain home --json`
// gives them. Go evaluates every prerequisite and decides whether a workflow
// can run: a card offers Run only when its view model lists the run action.
import type { Action, HomeView } from './protocol';
import { Check, ParamsForm, ProblemItem, Send, usePending } from './parts';

export function Home({ view, send }: { view: HomeView; send: Send }) {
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
      <section className="workflows">
        <h2>Workflows</h2>
        {view.workflows.map((w) => (
          <div className={`workflow ${w.ready ? 'ready' : 'not-ready'}`} key={w.name} data-workflow={w.name}>
            <h3>{w.name}</h3>
            {w.description ? <p>{w.description}</p> : null}
            <ul className="checks">
              {w.checks.map((c) => (
                <Check key={c.id} check={c} send={send} />
              ))}
            </ul>
            <RunForm name={w.name} run={w.actions.find((a) => a.id === 'run')} send={send} />
          </div>
        ))}
      </section>
    </div>
  );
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
