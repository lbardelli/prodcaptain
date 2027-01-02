// Settings (formerly Config): the connection to prodcaptain, the accounts, role
// defaults, models and budgets, as `prodcaptain config get --json` gives them,
// and the binary and live updates as the shim reports them. Each change is
// one `config set`, of a key the view names; Go checks the value. Signing in
// to an account runs the login action the view lists, which answers with the
// terminal to open. The connection's buttons are the shim's own commands.
//
// Two scopes (issue 272): This project, the open folder's profile, whose
// values win over the settings for its runs, each with the value the next
// run pins and where it comes from, changed with `profile set`; and All
// projects, the settings, each saying when the project overrides it. Without
// a project, only All projects shows, with Go's reason.
//
// Where CI runs (issue 325) is a choice in both scopes: GitHub-hosted CI or
// Local CI for all projects, and for this project either one or the same as
// all projects, an empty value for profile set. Choosing Local CI first says,
// in Go's words, that the repository's own pull requests then wait for a
// local result (issue 81). Each project whose next run uses Local CI shows
// its setup as Go read it, ready or not ready, each step with its fix: the
// button of a step ProdCaptain can do, confirmed first in Go's words when it
// changes the repository on GitHub, and the text a pull request adds. What a
// change of the mode answered, such as a variable still set to local after
// going back to GitHub-hosted CI, shows under the choice.
//
// This project's Review setup opens the project's setup view, inside
// Settings (J1.7, issue 350): Setup.tsx.
import { createContext, useContext, useState } from 'react';
import type { KeyboardEvent } from 'react';
import type { Host } from './App';
import type { CIReport, CISetup, CIStep, Connection, ConfigProject, ConfigView, ValueSource } from './protocol';
import { ActionResults, ConfirmDialog, Send, Setting } from './parts';

type Scope = 'project' | 'all';

export function Settings({ view, send, host, connection }: { view: ConfigView; send: Send; host: Host; connection?: Connection }) {
  const project = view.project;
  const [scope, setScope] = useState<Scope>('project');
  // The project value All projects' Go to it leads to, which takes the focus.
  const [focus, setFocus] = useState<string>();
  const shown: Scope = project ? scope : 'all';
  const answers = useCIAnswers(send);
  return (
    <CIAnswers.Provider value={answers}>
      <div className="settings">
        <header className="page-header">
          <div>
            <h1>Settings</h1>
            <p className="subtitle">Accounts, where CI runs, the models each role uses, and budgets, for this project or for all projects. Each change is saved as you make it.</p>
          </div>
        </header>
        <div className="page">
          <ConnectionPart connection={connection} host={host} />
          {project ? (
            <ScopeTabs
              project={project}
              shown={shown}
              pick={(s) => {
                setFocus(undefined);
                setScope(s);
              }}
            />
          ) : (
            <section className="section no-project" aria-labelledby="scope-all-title">
              <h2 id="scope-all-title">All projects</h2>
              <p className="quiet" role="status">
                {view.no_project}
              </p>
            </section>
          )}
          <div
            className={`scope scope-${shown}`}
            role={project ? 'tabpanel' : 'region'}
            id={`scope-panel-${shown}`}
            aria-labelledby={project ? `scope-tab-${shown}` : 'scope-all-title'}
            data-scope={shown}
          >
            {shown === 'project' && project ? (
              <ProjectScope view={view} project={project} send={send} focus={focus} navigate={host.navigate} />
            ) : (
              <AllProjects
                view={view}
                send={send}
                goTo={(key) => {
                  setFocus(key);
                  setScope('project');
                }}
              />
            )}
          </div>
        </div>
      </div>
    </CIAnswers.Provider>
  );
}

/**
 * What the CI actions of Settings answered, kept above both scopes so that it
 * outlives a switch of scope and shows on each card of a project: the setup
 * cards' steps, and the choices of the mode.
 */
interface CIAnswersValue {
  /** Sends an action whose answer is a setup, as ci variable gives it, or a change of the mode's report, as profile set gives it; nothing while busy. */
  act: (argv: string[]) => number | undefined;
  /** Sends a choice of the mode from the scope named key, whose report that scope shows. */
  choose: (key: string, argv: string[]) => void;
  /** The last choice of the mode sent from each scope, by its key. */
  choices: Readonly<Record<string, number>>;
  /** The project's setup as its newest answer gives it, else as read. */
  setupOf: (read: CISetup) => CISetup;
  /** Each project an answer put on GitHub-hosted CI with something to say, such as a variable still set to local, with its newest answer while that says hosted. */
  hosted: CISetup[];
  /** Whether a CI action is waiting for its answer or for the read after it: no other is sent meanwhile (CIMemo.waiting). */
  busy: boolean;
}

const CIAnswers = createContext<CIAnswersValue>({ act: () => undefined, choose: () => undefined, choices: {}, setupOf: (read) => read, hosted: [], busy: false });

/** The setups an action answered: its own, or each project of the report a change of the mode gave. */
function setupsOf(answer: unknown): CISetup[] {
  if (isSetup(answer)) {
    return [answer];
  }
  return (answer as { ci?: CIReport } | undefined)?.ci?.projects ?? [];
}

/**
 * The CI actions Settings sent and what became of them. App keeps it, so it
 * outlasts Settings itself: a failed read, or another screen, unmounts it.
 */
export interface CIMemo {
  /** Every CI action sent, in the order sent: one still waiting for its answer never hides an earlier one's. */
  sent: number[];
  /** The last choice of the mode sent from each scope, by its key. */
  choices: Record<string, number>;
  /** Each answer a later read replaced, as action:project. */
  read: Set<string>;
  /** The last CI action sent. */
  last?: number;
  /**
   * Whether the last CI action waits for its answer, or for the Settings read
   * that follows it: no other is sent meanwhile, as each reads GitHub and the
   * settings the other may change, and a choice of the mode is judged against
   * the settings it left.
   */
  waiting: boolean;
  /**
   * Whether the wait was restored from an earlier load: only such a wait ends
   * when a snapshot doesn't name its action as pending, for its answer may be
   * gone with a window that reloaded. One this load sent ends only with its
   * answer and the read after it, whatever an older snapshot says.
   */
  restored: boolean;
}

export function emptyCIMemo(): CIMemo {
  return { sent: [], choices: {}, read: new Set(), waiting: false, restored: false };
}

/** The memo App keeps, and how to say it changed. */
export const CIMemory = createContext<{ memo: CIMemo; changed: () => void }>({ memo: emptyCIMemo(), changed: () => undefined });

/**
 * A Settings read that came after the CI actions' answers: the panel posts
 * after an action's outcome only a read that started once the action had
 * finished. Each answer whose project its local_ci lists gives way to it, and
 * the last action, once answered, waits no more.
 */
export function readAgain(memo: CIMemo, view: ConfigView, results: ReadonlyMap<number, unknown>, outcomes: ReadonlyMap<number, boolean>): void {
  const listed = new Set((view.local_ci ?? []).map((s) => s.project));
  for (const id of memo.sent) {
    for (const s of setupsOf(results.get(id))) {
      if (listed.has(s.project)) {
        memo.read.add(`${id}:${s.project}`);
      }
    }
  }
  if (memo.last !== undefined && outcomes.has(memo.last)) {
    memo.waiting = false;
  }
}

/**
 * The answers of the CI actions of Settings. A project shows its newest
 * answer, in the order the actions were sent, whatever scope sent it, until a
 * later read of its setup replaces it (readAgain). A project the read doesn't
 * list keeps it. The CI actions go one at a time (CIMemo.waiting).
 */
function useCIAnswers(send: Send): CIAnswersValue {
  const results = useContext(ActionResults);
  const { memo, changed } = useContext(CIMemory);
  const answered = new Map<string, CISetup>();
  // The projects an answer put on GitHub-hosted CI with something to say: each keeps its card, with its newest answer, while that says hosted.
  const flagged = new Set<string>();
  // The newest answer first, in the order sent: an App loaded again numbers its actions afresh.
  for (const id of [...memo.sent].reverse()) {
    for (const s of setupsOf(results.get(id))) {
      if (memo.read.has(`${id}:${s.project}`)) {
        continue;
      }
      if (!answered.has(s.project)) {
        answered.set(s.project, s);
      }
      if (s.mode === 'hosted' && s.steps.length > 0) {
        flagged.add(s.project);
      }
    }
  }
  const act = (argv: string[]) => {
    if (memo.waiting) {
      return undefined;
    }
    const id = send(argv);
    memo.sent.push(id);
    memo.last = id;
    memo.waiting = true;
    memo.restored = false;
    changed();
    return id;
  };
  return {
    act,
    choose: (key, argv) => {
      const id = act(argv);
      if (id !== undefined) {
        memo.choices[key] = id;
        changed();
      }
    },
    choices: memo.choices,
    setupOf: (r) => answered.get(r.project) ?? r,
    hosted: [...flagged].map((p) => answered.get(p)!).filter((s) => s.mode === 'hosted'),
    busy: memo.waiting,
  };
}

const SCOPES: Scope[] = ['project', 'all'];

/** The two scopes as tabs: arrow keys, Home and End move between them, as a tab list's do. */
function ScopeTabs({ project, shown, pick }: { project: ConfigProject; shown: Scope; pick: (s: Scope) => void }) {
  const move = (e: KeyboardEvent<HTMLDivElement>) => {
    const i = SCOPES.indexOf(shown);
    const to: Record<string, number> = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: SCOPES.length - 1 };
    if (!(e.key in to)) {
      return;
    }
    e.preventDefault();
    const next = SCOPES[(to[e.key] + SCOPES.length) % SCOPES.length];
    pick(next);
    document.getElementById(`scope-tab-${next}`)?.focus();
  };
  return (
    <div className="tabs scope-tabs" role="tablist" aria-label="Which settings to change" onKeyDown={move}>
      {SCOPES.map((s) => (
        <button
          key={s}
          role="tab"
          id={`scope-tab-${s}`}
          aria-selected={shown === s}
          aria-controls={`scope-panel-${s}`}
          tabIndex={shown === s ? 0 : -1}
          onClick={() => pick(s)}
        >
          {s === 'project' ? `This project: ${project.id}` : 'All projects'}
        </button>
      ))}
    </div>
  );
}

/** Where a value comes from, as the operator reads it. */
const SOURCE_WORDS: Record<ValueSource, string> = {
  project: 'this project',
  settings: 'your settings for all projects',
  default: 'the default',
};

/** A value as an editor holds it: '' for none. */
function text(v: string | number | null | undefined): string {
  return v === null || v === undefined ? '' : String(v);
}

/** The keys under prefix, split into their middle part and the rest. */
function grouped(keys: string[], prefix: string): Map<string, { key: string; field: string }[]> {
  const out = new Map<string, { key: string; field: string }[]>();
  for (const key of keys) {
    if (!key.startsWith(prefix)) {
      continue;
    }
    const [group, ...rest] = key.slice(prefix.length).split('.');
    const list = out.get(group) ?? [];
    list.push({ key, field: rest.join('.') });
    out.set(group, list);
  }
  return out;
}

/**
 * This project: each role field and budget with the project's own value to
 * change, and the value its next run pins, with where it comes from. Remove
 * gives the settings', or the default, back to the project.
 */
function ProjectScope({ view, project, send, focus, navigate }: { view: ConfigView; project: ConfigProject; send: Send; focus?: string; navigate: Host['navigate'] }) {
  const roles = grouped(view.keys, 'roles.');
  const budgets = grouped(view.keys, 'budgets.');
  const value = (key: string, label: string, name: string) => {
    const v = project.values[key];
    const own = v?.source === 'project' ? text(v.value) : '';
    return <ProjectValue key={`${key}=${own}`} project={project} settingKey={key} label={label} name={name} own={own} send={send} focus={focus === key} />;
  };
  return (
    <>
      <section className="section project-scope">
        <p className="scope-line">
          Values set here apply to the runs of {project.id} only, and win over your settings for all projects. Remove one, and your setting or the default applies again. A run
          already started keeps the values it started with.
        </p>
        <p className="quiet">
          Saved in <code>{project.path}</code>
        </p>
        {project.problem ? (
          <p className="refused" role="status">
            {project.problem}
          </p>
        ) : null}
        {project.model_lists.length > 0 ? (
          <p className="model-lists">
            This project lists its own {project.model_lists.join(' and ')} models, which replace yours for its runs. Change them in its profile.
          </p>
        ) : null}
      </section>
      <section className="section project-setup" aria-labelledby="project-setup-title">
        <h2 id="project-setup-title">Setup</h2>
        <p className="quiet">What you allowed, what ProdCaptain worked out and repaired, what only you can provide, and the last known results of the checks. Opening it runs no check.</p>
        <button className="review-setup" onClick={() => navigate({ screen: 'settings', view: 'setup' })}>
          Review setup
        </button>
      </section>
      <ProjectCIMode view={view} project={project} send={send} focus={focus === CI_MODE_KEY} />
      <section className="section roles">
        <h2>Roles</h2>
        {[...roles].map(([role, fields]) => (
          <div className="role" key={role} data-role={role}>
            <h3>{role}</h3>
            {fields.map((f) => value(f.key, f.field, `${role} ${f.field}, this project`))}
          </div>
        ))}
      </section>
      <section className="section budgets">
        <h2>Budgets</h2>
        {[...budgets.keys()].map((name) => value(`budgets.${name}`, name, `${name} budget, this project`))}
      </section>
    </>
  );
}

function ProjectValue(props: { project: ConfigProject; settingKey: string; label: string; name: string; own: string; send: Send; focus: boolean }) {
  const { project, settingKey, send } = props;
  const v = project.values[settingKey];
  const next = text(v?.value);
  const from = SOURCE_WORDS[v?.source ?? 'default'];
  const command = ['profile', 'set', settingKey, `--profile=${project.id}`];
  return (
    <Setting
      label={props.label}
      settingKey={settingKey}
      value={props.own}
      send={send}
      command={command}
      name={props.name}
      placeholder={next ? `${next}, from ${from}` : 'not set'}
      autoFocus={props.focus}
    >
      <span className="setting-note" data-source={v?.source ?? 'default'}>
        {next ? (
          <>
            Next run: <code>{next}</code>, from {from}.
          </>
        ) : (
          "Next run: the CLI's own default."
        )}
      </span>
      {v?.source === 'project' ? (
        <button type="button" className="remove-project-value" aria-label={`Remove ${props.name}`} onClick={() => send([...command, '--', ''])}>
          Remove
        </button>
      ) : null}
    </Setting>
  );
}

/** All projects: the settings, as before, each saying when the open project overrides it. */
function AllProjects({ view, send, goTo }: { view: ConfigView; send: Send; goTo: (key: string) => void }) {
  return (
    <>
      <p className="scope-line">Your settings apply to every project, except where a project sets its own value.</p>
      <Accounts accounts={view.accounts} send={send} />
      <AllCIMode view={view} send={send} goTo={goTo} />
      <Roles view={view} send={send} goTo={goTo} />
      <Models view={view} send={send} />
      <Budgets view={view} send={send} goTo={goTo} />
    </>
  );
}

/** The key of where CI runs (J1.6, issue 325), as config set and profile set take it. */
const CI_MODE_KEY = 'ci.mode';

/** The CI modes, as the operator reads them. */
const CI_MODES: Record<string, string> = { hosted: 'GitHub-hosted CI', local: 'Local CI' };

/** What the CI modes do, under either scope. */
function CINote() {
  return (
    <p className="quiet ci-note">
      GitHub-hosted CI runs the repository&apos;s workflow on every pull request. Local CI uses the checks ProdCaptain runs on your Mac for pull requests from the
      repository&apos;s own branches; a pull request from a fork always runs on GitHub. A run keeps the mode it started with. Choosing a mode changes nothing on GitHub: each
      step of a repository&apos;s setup that ProdCaptain can do has its own button, which asks you first, and the user guide&apos;s Local CI setup has the rest.
    </p>
  );
}

/**
 * The choice of a CI mode, as one command that takes the mode after --: Local
 * CI asks first, with Go's notice; Keep it leaves the choice as it was. What
 * the last change answered is its report.
 */
function useCIChoice(key: string, notice: string | undefined, command: string[]) {
  const results = useContext(ActionResults);
  const answers = useContext(CIAnswers);
  // The value waiting for the operator's answer, which turns Local CI on.
  const [asking, setAsking] = useState<string>();
  const [kept, setKept] = useState(0);
  const sent = answers.choices[key];
  const report = sent === undefined ? undefined : (results.get(sent) as { ci?: CIReport } | undefined)?.ci;
  // turnsLocal: the value makes the next run use Local CI, as "Same as all projects" does when all projects use it.
  const choose = (value: string, turnsLocal: boolean) => {
    if (turnsLocal && notice) {
      setAsking(value);
    } else {
      answers.choose(key, [...command, '--', value]);
    }
  };
  const dialog = asking !== undefined ? (
    <ConfirmDialog
      title="Turn Local CI on?"
      body={notice ?? ''}
      yes="Yes, use Local CI"
      action="ci-local"
      onYes={() => {
        setAsking(undefined);
        answers.choose(key, [...command, '--', asking]);
      }}
      onKeep={() => {
        setAsking(undefined);
        setKept((n) => n + 1);
      }}
    />
  ) : null;
  return { choose, dialog, report, kept, busy: answers.busy };
}

/** Where CI runs for all projects: the settings' mode, and the open project's own when it overrides it. */
function AllCIMode({ view, send, goTo }: { view: ConfigView; send: Send; goTo: (key: string) => void }) {
  const mode = view.ci?.mode ?? 'hosted';
  const { choose, dialog, report, kept, busy } = useCIChoice('all', view.local_ci_notice, ['config', 'set', CI_MODE_KEY]);
  return (
    <section className="section ci-mode">
      <h2>Where CI runs</h2>
      <form className="setting" data-key={CI_MODE_KEY} onSubmit={(e) => e.preventDefault()}>
        <label>
          <span className="setting-label">mode</span>
          <select key={`${mode}:${kept}`} defaultValue={mode} aria-label="Where CI runs, all projects" disabled={busy} onChange={(e) => choose(e.target.value, e.target.value === 'local')}>
            {Object.entries(CI_MODES).map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
        </label>
        <Overridden project={view.project} settingKey={CI_MODE_KEY} goTo={goTo} />
      </form>
      <CINote />
      <CIBusy busy={busy} />
      {dialog}
      <ChangeReport report={report} />
      <AnsweredHosted view={view} send={send} />
      <CISetups setups={view.local_ci ?? []} send={send} />
    </section>
  );
}

/** Where CI runs for this project: its own mode, or the one for all projects, and what its next run uses, from where. */
function ProjectCIMode({ view, project, send, focus }: { view: ConfigView; project: ConfigProject; send: Send; focus: boolean }) {
  const v = project.values[CI_MODE_KEY];
  const own = v?.source === 'project' ? text(v.value) : '';
  const next = text(v?.value) || 'hosted';
  // Same as all projects asks too when all projects use Local CI.
  const inherits = view.ci?.mode === 'local' ? 'local' : 'hosted';
  const { choose, dialog, kept, busy } = useCIChoice(`project:${project.id}`, view.local_ci_notice, ['profile', 'set', CI_MODE_KEY, `--profile=${project.id}`]);
  return (
    <section className="section ci-mode">
      <h2>Where CI runs</h2>
      <form className="setting" data-key={CI_MODE_KEY} onSubmit={(e) => e.preventDefault()}>
        <label>
          <span className="setting-label">mode</span>
          <select
            key={`${own}:${kept}`}
            defaultValue={own}
            aria-label="Where CI runs, this project"
            disabled={busy}
            autoFocus={focus}
            onChange={(e) => choose(e.target.value, next !== 'local' && (e.target.value === 'local' || (e.target.value === '' && inherits === 'local')))}
          >
            <option value="">Same as all projects</option>
            {Object.entries(CI_MODES).map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </select>
        </label>
        <span className="setting-note" data-source={v?.source ?? 'default'}>
          Next run: {CI_MODES[next] ?? next}, from {SOURCE_WORDS[v?.source ?? 'default']}.
        </span>
      </form>
      <CINote />
      <CIBusy busy={busy} />
      {dialog}
      <AnsweredHosted view={view} only={project.id} send={send} />
      <CISetups setups={(view.local_ci ?? []).filter((s) => s.project === project.id)} send={send} own />
    </section>
  );
}

/** While a CI change waits for its answer, the others wait for it. */
function CIBusy({ busy }: { busy: boolean }) {
  return busy ? (
    <p className="quiet ci-busy" role="status">
      Waiting for the last change to answer: CI changes go one at a time.
    </p>
  ) : null;
}

/**
 * What the last choice of the mode for all projects answered: each project it
 * applied to then, named. A project may have set its own mode since: This
 * project and each project's setup say what its next run uses.
 */
function ChangeReport({ report }: { report?: CIReport }) {
  if (!report) {
    return null;
  }
  const names = report.projects.map((p) => p.project);
  const mode = CI_MODES[report.mode] ?? report.mode;
  return (
    <div className="ci-report" role="status">
      <p className="quiet">
        {names.length === 0
          ? `When you chose ${mode}, no project took it from your settings: each set its own.`
          : `When you chose ${mode}, it applied to ${names.join(', ')}: each project that set no mode of its own.`}
      </p>
    </div>
  );
}

/**
 * Each project a change of the mode, from either scope or a card, put on
 * GitHub-hosted CI with something to say, such as a repository whose
 * variable still says local. A project the snapshot still lists on Local CI
 * shows it on its card there instead. With only, that one project, whose own
 * card it is.
 */
function AnsweredHosted({ view, only, send }: { view: ConfigView; only?: string; send: Send }) {
  const { hosted } = useContext(CIAnswers);
  const listed = new Set((view.local_ci ?? []).map((s) => s.project));
  const shown = hosted.filter((s) => (only === undefined || s.project === only) && !listed.has(s.project));
  if (shown.length === 0) {
    return null;
  }
  return (
    <div className="ci-report" role="status">
      {shown.map((s) => (
        <CISetupCard key={s.project} setup={s} send={send} own={only !== undefined} />
      ))}
    </div>
  );
}

/** Each project whose next run uses Local CI, with its setup. */
function CISetups({ setups, send, own }: { setups: CISetup[]; send: Send; own?: boolean }) {
  if (setups.length === 0) {
    return null;
  }
  return (
    <div className="ci-setups">
      {setups.map((s) => (
        <CISetupCard key={s.project} setup={s} send={send} own={own} />
      ))}
    </div>
  );
}

/** The words of a step's status. */
const STEP_WORDS: Record<CIStep['status'], string> = { done: 'Done', missing: 'Missing', warning: 'To do', note: 'Note' };

/**
 * One project's CI setup: Local CI ready or not ready, never simply on, and
 * each step with its status and fix. A step ProdCaptain can do has a button,
 * which asks first, in Go's words, when it changes the repository on GitHub;
 * a step that needs a pull request shows the text to add. What a step's
 * action answered shows in place of the setup read, until a later read of it
 * comes in (useCIAnswers). A step whose action is profile set has its button
 * only on This project, own, as profile set is offered only there: elsewhere
 * its fix names the command.
 */
function CISetupCard({ setup: read, send, own }: { setup: CISetup; send?: Send; own?: boolean }) {
  const answers = useContext(CIAnswers);
  const [asking, setAsking] = useState<CIStep>();
  const setup = answers.setupOf(read);
  const act = (argv: string[]) => {
    answers.act(argv);
  };

  const offered = (st: CIStep) => st.status !== 'done' && st.action !== undefined && st.action.length > 0 && send !== undefined && (own === true || st.action[0] !== 'profile');
  const title =
    setup.mode === 'local'
      ? `${setup.project}: Local CI is ${setup.ready ? 'ready' : 'not ready'}`
      : setup.ready
        ? `${setup.project}: GitHub-hosted CI`
        : `${setup.project}: GitHub-hosted CI, and the repository is still set up for Local CI`;
  return (
    <div className={`card ci-setup ${setup.ready ? 'ci-ready' : 'ci-not-ready'}`} data-project={setup.project} data-mode={setup.mode}>
      <h3>{title}</h3>
      {setup.repo ? <p className="quiet">Repository {setup.repo}</p> : null}
      <ul className="ci-steps">
        {setup.steps.map((st) => (
          <li key={st.id} className={`ci-step ci-step-${st.status}`} data-step={st.id}>
            <span className="ci-step-status">{STEP_WORDS[st.status]}</span>: <span className="ci-step-message">{st.message}</span>
            {st.status !== 'done' && st.fix ? (
              <span className="ci-step-fix">
                {' '}
                Fix: <code>{st.fix}</code>
              </span>
            ) : null}
            {st.status !== 'done' && st.text ? (
              <>
                <p className="quiet">This step needs a pull request: add this to the repository&apos;s workflow.</p>
                <pre className="ci-step-text">{st.text}</pre>
              </>
            ) : null}
            {offered(st) ? (
              <button className="ci-step-action" data-action={st.id} disabled={answers.busy} onClick={() => (st.confirm ? setAsking(st) : act(st.action!))}>
                {st.label ?? 'Do it'}
              </button>
            ) : null}
          </li>
        ))}
      </ul>
      {asking?.confirm && send ? (
        <ConfirmDialog
          {...asking.confirm}
          action={`ci-${asking.id}`}
          onYes={() => {
            setAsking(undefined);
            act(asking.action!);
          }}
          onKeep={() => setAsking(undefined)}
        />
      ) : null}
    </div>
  );
}

/** Whether an action's answer is a project's CI setup. */
function isSetup(answer: unknown): answer is CISetup {
  const s = answer as CISetup | undefined;
  return typeof s === 'object' && s !== null && typeof s.project === 'string' && Array.isArray(s.steps) && typeof s.ready === 'boolean';
}

/** The note on a setting the open project overrides: its value there, and the way to it. */
function Overridden({ project, settingKey, goTo }: { project?: ConfigProject; settingKey: string; goTo: (key: string) => void }) {
  const v = project?.values[settingKey];
  if (!project || v?.source !== 'project') {
    return null;
  }
  return (
    <span className="setting-note overridden">
      This project, {project.id}, overrides it: its runs use <code>{text(v.value)}</code>.{' '}
      <button type="button" className="go-to-project" aria-label={`Go to it: ${project.id}'s ${settingKey}`} onClick={() => goTo(settingKey)}>
        Go to it
      </button>
    </span>
  );
}

/** What the live updates' state reads as. */
const LIVE: Record<Connection['live'], string> = {
  on: 'Live updates are on.',
  starting: 'Live updates are starting.',
  stopped: 'Live updates stopped. Restart them to see runs change.',
  off: 'prodcaptain is not set up.',
};

/** Connection: the binary in use, its version, the live updates, and the shim's fixes. */
function ConnectionPart({ connection, host }: { connection?: Connection; host: Host }) {
  return (
    <section className="section connection">
      <h2>Connection</h2>
      <div className="card">
        <dl>
          <dt>prodcaptain</dt>
          <dd>
            <code>{connection?.binary ?? 'not found'}</code>
          </dd>
          <dt>Version</dt>
          <dd>{connection?.version ?? 'unknown'}</dd>
          <dt>Live updates</dt>
          <dd className={`live-${connection?.live ?? 'off'}`}>{LIVE[connection?.live ?? 'off']}</dd>
        </dl>
        <div className="row-actions">
          <button className="restart-watch" onClick={() => host.command('restart-watch')}>
            Restart live updates
          </button>
          <button className="locate-binary" onClick={() => host.command('locate-binary')}>
            Find prodcaptain again
          </button>
        </div>
      </div>
    </section>
  );
}

/** The action labels people read, by action ID; any other ID is shown as it is. */
const ACTION_LABELS: Record<string, string> = { login: 'Sign in' };

function Accounts({ accounts, send }: { accounts: ConfigView['accounts']; send: Send }) {
  return (
    <section className="section accounts">
      <h2>Accounts</h2>
      <table>
        <thead>
          <tr>
            <th>Account</th>
            <th>Billing</th>
            <th>Order</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {accounts.map((a) => (
            <tr key={`${a.provider}-${a.n}`} data-account={`${a.provider} ${a.n}`}>
              <td>
                {a.provider} {a.n}
                {a.label ? ` (${a.label})` : ''}
              </td>
              <td>{a.billing}</td>
              <td>{a.order}</td>
              <td>
                {a.refused ? <span className="refused">{a.refused}</span> : null}
                {a.actions.map((act) => (
                  <button key={act.id} className={`action-${act.id}`} onClick={() => send(act.argv)}>
                    {ACTION_LABELS[act.id] ?? act.id}
                  </button>
                ))}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

function Roles({ view, send, goTo }: { view: ConfigView; send: Send; goTo: (key: string) => void }) {
  const roles = grouped(view.keys, 'roles.');
  return (
    <section className="section roles">
      <h2>Role defaults</h2>
      {[...roles].map(([role, fields]) => (
        <div className="role" key={role} data-role={role}>
          <h3>{role}</h3>
          {fields.map((f) => {
            const value = view.roles?.[role]?.[f.field] ?? '';
            return (
              <Setting key={`${f.key}=${value}`} label={f.field} settingKey={f.key} value={value} send={send} name={`${role} ${f.field}, all projects`}>
                <Overridden project={view.project} settingKey={f.key} goTo={goTo} />
              </Setting>
            );
          })}
        </div>
      ))}
    </section>
  );
}

function Budgets({ view, send, goTo }: { view: ConfigView; send: Send; goTo: (key: string) => void }) {
  const budgets = [...grouped(view.keys, 'budgets.').keys()];
  return (
    <section className="section budgets">
      <h2>Budgets</h2>
      {budgets.map((name) => {
        const n = view.budgets?.[name];
        const value = n === undefined ? '' : String(n);
        const key = `budgets.${name}`;
        return (
          <Setting key={`${name}=${value}`} label={name} settingKey={key} value={value} send={send} name={`${name} budget, all projects`}>
            <Overridden project={view.project} settingKey={key} goTo={goTo} />
          </Setting>
        );
      })}
    </section>
  );
}

/** A listed model's field as config set takes it: efforts as a comma list. */
function modelValue(m: NonNullable<ConfigView['models']>[string][number], field: string): string {
  const v = (m as Record<string, unknown>)[field];
  return Array.isArray(v) ? v.join(',') : typeof v === 'string' ? v : '';
}

function Models({ view, send }: { view: ConfigView; send: Send }) {
  return (
    <section className="section models">
      <h2>Models</h2>
      {view.project && view.project.model_lists.length > 0 ? (
        <p className="model-lists">
          This project, {view.project.id}, lists its own {view.project.model_lists.join(' and ')} models, which replace these for its runs. Change them in its profile.
        </p>
      ) : null}
      {view.providers.map((provider) => (
        <div className="provider" key={provider} data-provider={provider}>
          <h3>{provider}</h3>
          {(view.models?.[provider] ?? []).map((m) => (
            <div className="model" key={m.id} data-model={m.id}>
              <h4>{m.id}</h4>
              {view.model_fields.map((field) => {
                const value = modelValue(m, field);
                const key = `models.${provider}.${m.id}.${field}`;
                return <Setting key={`${key}=${value}`} label={field} settingKey={key} value={value} send={send} />;
              })}
              <button className="danger remove-model" onClick={() => send(['config', 'set', `models.${provider}.${m.id}`, '--', ''])}>
                Remove {m.id}
              </button>
            </div>
          ))}
        </div>
      ))}
      <AddModel view={view} send={send} />
    </section>
  );
}

/** Lists a new model: its provider, ID and a first field's value. */
function AddModel({ view, send }: { view: ConfigView; send: Send }) {
  const [provider, setProvider] = useState(view.providers[0] ?? '');
  const [id, setId] = useState('');
  const [field, setField] = useState(view.model_fields[0] ?? '');
  const [value, setValue] = useState('');
  return (
    <form
      className="add-model"
      onSubmit={(e) => {
        e.preventDefault();
        send(['config', 'set', `models.${provider}.${id}.${field}`, '--', value]);
      }}
    >
      <h3>List a model</h3>
      <label>
        <span className="setting-label">provider</span>
        <select value={provider} onChange={(e) => setProvider(e.target.value)}>
          {view.providers.map((p) => (
            <option key={p}>{p}</option>
          ))}
        </select>
      </label>
      <label>
        <span className="setting-label">model ID</span>
        <input name="id" required value={id} onChange={(e) => setId(e.target.value)} />
      </label>
      <label>
        <span className="setting-label">field</span>
        <select value={field} onChange={(e) => setField(e.target.value)}>
          {view.model_fields.map((f) => (
            <option key={f}>{f}</option>
          ))}
        </select>
      </label>
      <label>
        <span className="setting-label">value</span>
        <input name="value" required value={value} onChange={(e) => setValue(e.target.value)} />
      </label>
      <button type="submit">Add</button>
    </form>
  );
}
