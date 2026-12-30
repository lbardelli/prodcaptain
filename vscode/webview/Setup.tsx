// The project's setup view, inside Settings (J1.7, issue 350): what
// `prodcaptain setup --review --json` gives, drawn as it is. It shows the last
// known results at once and runs no check until the operator asks. Diagnose,
// Fix and Stop, and each answer to an outstanding requirement, run the
// command Go names for them, with Go's params; Go also decides whether each
// is available, and says when it will be. The view holds no setup logic: it
// only draws and sends.
import { useEffect } from 'react';
import type { Host } from './App';
import type { SetupAnswer, SetupButton, SetupDiagnosis, SetupRequirement, SetupView, SetupWork } from './protocol';
import { Send, usePending } from './parts';

/** The words of each diagnosed state, as `prodcaptain setup` prints them. */
const STATE_WORDS: Record<string, string> = {
  ready: 'Ready',
  repairable: 'Repairable by ProdCaptain',
  operator: 'Needs you',
  code: "Failing because of the project's code",
};

/** The work at hand, as the operator reads it. */
const FORM_WORDS: Record<string, string> = { diagnose: 'Diagnosing', fix: 'Fixing' };

/** A date as the view shows it: the day, in the operator's own format. */
function day(at: string): string {
  const d = new Date(at);
  return Number.isNaN(d.getTime()) ? at : d.toLocaleDateString();
}

/** A sentence Go wrote in lower case, as the first of a line. */
function sentence(s: string): string {
  return s ? s[0].toUpperCase() + s.slice(1) + (/[.!?]$/.test(s) ? '' : '.') : s;
}

/**
 * The view with every list a list: a list Go leaves out or gives as null
 * draws as empty, never as a screen that fails, which would take the whole
 * panel with it.
 */
function lists(view: SetupView): SetupView {
  const d = view.diagnosis;
  return {
    ...view,
    permissions: view.permissions ?? [],
    worked_out: view.worked_out ?? [],
    repairs: view.repairs ?? [],
    missing: (view.missing ?? []).map((q) => ({ ...q, deliveries: q.deliveries ?? [], answers: q.answers ?? [] })),
    proposals: view.proposals ?? [],
    diagnosis: d ? { ...d, checks: d.checks ?? [], uncovered: d.uncovered ?? [] } : null,
    working: view.working ?? null,
    buttons: view.buttons ?? [],
  };
}

export function SetupScreen({ view: given, send: post, host, question }: { view: SetupView; send: Send; host: Host; question?: string }) {
  const view = lists(given);
  const [pending, send] = usePending(post);
  const asked = question ? view.missing.find((q) => q.check === question) : undefined;
  useEffect(() => {
    // Opened at a question (J5.7): it takes the focus, once per opening.
    if (question) {
      const at = document.getElementById(`question-${question}`);
      at?.scrollIntoView?.({ block: 'center' });
      at?.focus();
    }
  }, [question]);
  return (
    <div className="settings setup-view" data-view="setup">
      <header className="page-header">
        <div>
          <h1>Settings</h1>
          <p className="subtitle">The setup of {view.project}: what you allowed, what ProdCaptain worked out and repaired, and what only you can provide.</p>
        </div>
        <button className="back-to-settings" onClick={() => host.navigate({ screen: 'settings' })}>
          Back to Settings
        </button>
      </header>
      <div className="page">
        {view.changed ? (
          <p className="setup-changed" role="status">
            {sentence(view.changed)}
          </p>
        ) : null}
        {view.continued && view.continued.length > 0 ? (
          <ul className="setup-continued" role="status">
            {view.continued.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        ) : null}
        {question && !asked ? (
          <p className="question-answered" role="status">
            Nothing waits for {question} any more: its question is answered, and the deliveries that waited for it continue.
          </p>
        ) : null}
        <Actions view={view} send={send} pending={pending} />
        <Questions missing={view.missing} send={send} pending={pending} main={(asked ?? view.missing[0])?.check} />
        <Results diagnosis={view.diagnosis} />
        <Allowed view={view} />
        <WorkedOut view={view} />
      </div>
    </div>
  );
}

/** Diagnose and Fix, and Stop while one works: each Go's command, or when it will be available. */
function Actions({ view, send, pending }: { view: SetupView; send: Send; pending: boolean }) {
  return (
    <section className="section setup-actions" aria-labelledby="setup-actions-title">
      <h2 id="setup-actions-title">Diagnose and fix</h2>
      <p className="quiet">
        Diagnose runs each check on a separate copy of the code, so your uncommitted work isn&apos;t touched. Fix also repairs what your permissions allow, asks one question
        for what only you can provide, and continues the deliveries waiting for an answer. No check runs until you press one.
      </p>
      {view.working ? <Working work={view.working} /> : null}
      <div className="row-actions setup-buttons">
        {view.buttons.map((b) => (
          <HeldButton
            key={b.id}
            button={b}
            // The one blue button (ADR-017): Fix, unless a question waits for an answer.
            className={`${b.id === 'fix' && view.missing.length === 0 ? 'primary ' : ''}setup-${b.id}`}
            data={{ 'data-button': b.id }}
            describedBy={whenId(view.buttons, b, '')}
            // Stop is never held by the work it stops.
            pending={pending && b.id !== 'stop'}
            onClick={() => send(b.argv)}
          />
        ))}
      </div>
      <Whens buttons={view.buttons} prefix="" />
    </section>
  );
}

/** The id of the line that says when b will be available: one line for the buttons held for the same reason. */
function whenId(buttons: SetupButton[], b: SetupButton, prefix: string): string | undefined {
  if (b.available || !b.when) {
    return undefined;
  }
  const first = buttons.find((x) => !x.available && x.when === b.when) ?? b;
  return `when-${prefix}${first.id}`;
}

/** Which check the work at hand is on, or the run it waits for. */
function Working({ work }: { work: SetupWork }) {
  const what = FORM_WORDS[work.form] ?? work.form;
  const forRun = work.for ? ` run ${work.for}'s files` : '';
  return (
    <p className="setup-working" role="status" aria-live="polite" data-form={work.form}>
      <span className="icon icon-working" aria-hidden="true">
        …
      </span>{' '}
      {work.waiting_for
        ? `${what}${forRun}: waiting for run ${work.waiting_for} to finish.`
        : work.check
          ? `${what}${forRun}: check ${work.check}, ${work.n ?? 0} of ${work.of ?? 0}.`
          : `${what}${forRun}: starting.`}
    </p>
  );
}

/** A button Go may hold: disabled, and described by the line that says when it will be available. */
function HeldButton(props: { button: SetupButton; className: string; data: Record<string, string>; describedBy?: string; pending: boolean; onClick: () => void }) {
  const { button } = props;
  return (
    <button className={props.className} {...props.data} disabled={!button.available || props.pending} aria-describedby={props.describedBy} onClick={props.onClick}>
      {button.label}
    </button>
  );
}

/** When each button that isn't available will be, once for the buttons held for the same reason. */
function Whens({ buttons, prefix }: { buttons: SetupButton[]; prefix: string }) {
  const said = new Map<string, SetupButton[]>();
  for (const b of buttons) {
    if (!b.available && b.when) {
      said.set(b.when, [...(said.get(b.when) ?? []), b]);
    }
  }
  if (said.size === 0) {
    return null;
  }
  return (
    <ul className="setup-whens helper">
      {[...said].map(([when, held]) => (
        <li key={when} id={whenId(buttons, held[0], prefix)} data-when={held.map((b) => b.id).join(',')}>
          {held.map((b) => b.label).join(' and ')}: {when}
        </li>
      ))}
    </ul>
  );
}

/** Each outstanding requirement, as a question with its answer buttons and the deliveries waiting for it. */
function Questions({ missing, send, pending, main }: { missing: SetupRequirement[]; send: Send; pending: boolean; main?: string }) {
  return (
    <section className="section setup-questions" aria-labelledby="setup-questions-title">
      <h2 id="setup-questions-title">What only you can provide</h2>
      {missing.length === 0 ? (
        <p className="quiet nothing-missing">Nothing: no check waits for you.</p>
      ) : (
        <ul className="list-card questions">
          {missing.map((q) => (
            <li key={q.check} id={`question-${q.check}`} className="question" data-check={q.check} tabIndex={-1}>
              <div className="question-body">
                <p className="question-text">{q.text}</p>
                <Deliveries q={q} />
                <div className="row-actions answers">
                  {q.answers.map((a: SetupAnswer, i) => (
                    <HeldButton
                      key={a.id}
                      button={a}
                      // The one blue button: the first answer of the question the view opened at, or of the first.
                      className={`${i === 0 && q.check === main ? 'primary ' : ''}answer-${a.id}`}
                      data={{ 'data-answer': a.id }}
                      describedBy={whenId(q.answers, a, `${q.check}-`)}
                      pending={pending}
                      onClick={() => send(a.argv, a.params)}
                    />
                  ))}
                </div>
                <Whens buttons={q.answers} prefix={`${q.check}-`} />
              </div>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function Deliveries({ q }: { q: SetupRequirement }) {
  if (q.deliveries.length === 0) {
    return <p className="quiet deliveries">No delivery waits for it yet: a run that needs check {q.check} would.</p>;
  }
  return (
    <div className="deliveries">
      <p className="quiet">
        {q.deliveries.length === 1 ? 'One delivery waits' : `${q.deliveries.length} deliveries wait`} for it, with its patch kept; once it is answered, each continues by
        itself.
      </p>
      <ul>
        {q.deliveries.map((d) => (
          <li key={d.run} data-run={d.run}>
            Run {d.run}
            {d.issue ? `, issue #${d.issue.replace(/^#/, '')}` : ''}, since {day(d.since)}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** The last known results: shown at once, never run by opening the view. */
function Results({ diagnosis }: { diagnosis: SetupDiagnosis | null }) {
  return (
    <section className="section setup-results" aria-labelledby="setup-results-title">
      <h2 id="setup-results-title">Last known results</h2>
      {!diagnosis ? (
        <p className="quiet no-diagnosis">No check has been diagnosed yet. Diagnose runs them, on a separate copy.</p>
      ) : (
        <>
          <p className="helper">
            Diagnosed {new Date(diagnosis.at).toLocaleString()}
            {diagnosis.for ? `, on run ${diagnosis.for}'s files` : ''}. No check ran when this view opened.
          </p>
          {diagnosis.checks.length === 0 ? <p className="quiet">The profile has no check to diagnose.</p> : null}
          <ul className="list-card diagnosed">
            {diagnosis.checks.map((c) => (
              <li key={c.id} data-check={c.id} data-state={c.state}>
                <div>
                  <p>
                    <code>{c.id}</code> <span className="quiet">({c.required ? 'required' : 'optional'})</span>: <strong>{STATE_WORDS[c.state] ?? c.state}</strong>
                  </p>
                  <p className="quiet">{c.reason}</p>
                  {c.next ? <p className="helper">Next: {c.next}</p> : null}
                </div>
              </li>
            ))}
          </ul>
          {diagnosis.uncovered.length > 0 ? (
            <div className="uncovered">
              <h3>No check covers</h3>
              <ul>
                {diagnosis.uncovered.map((u) => (
                  <li key={u.id} data-uncovered={u.id}>
                    <code>{u.command}</code> <span className="quiet">(found in {u.source})</span>: {u.why} To add it as a check: <code>prodcaptain setup --confirm={u.id}</code>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </>
      )}
    </section>
  );
}

/** What the operator allowed, in plain words. */
function Allowed({ view }: { view: SetupView }) {
  return (
    <section className="section setup-allowed" aria-labelledby="setup-allowed-title">
      <h2 id="setup-allowed-title">What you allowed</h2>
      <ul>
        {view.permissions.map((p) => (
          <li key={p.id} data-permission={p.id} data-allowed={String(p.allowed)}>
            <strong>{p.id}</strong>: {p.allowed ? 'allowed' : 'not allowed'}. {p.text}
          </li>
        ))}
      </ul>
    </section>
  );
}

/** What ProdCaptain worked out, from where, what it repaired, in which run, and the command changes it proposes. */
function WorkedOut({ view }: { view: SetupView }) {
  return (
    <section className="section setup-worked-out" aria-labelledby="setup-worked-title">
      <h2 id="setup-worked-title">What ProdCaptain worked out and repaired</h2>
      {view.worked_out.length === 0 ? <p className="quiet">Nothing the checks need beyond the code.</p> : null}
      <ul className="worked-out">
        {view.worked_out.map((w) => (
          <li key={`${w.text}:${w.source}`}>
            {w.text} <span className="quiet">(from {w.source})</span>
          </li>
        ))}
      </ul>
      <h3>Repairs</h3>
      {view.repairs.length === 0 ? <p className="quiet">None.</p> : null}
      <ul className="repairs">
        {view.repairs.map((r) => (
          <li key={r.id} data-repair={r.id}>
            {sentence(r.text)} In run {r.run}, {day(r.at)}
            {r.versions ? `, with ${r.versions}` : ''}. <span className="quiet">Undo it: </span>
            <code>prodcaptain setup --undo={r.id}</code>
          </li>
        ))}
      </ul>
      {view.proposals.length > 0 ? (
        <>
          <h3>Command changes that would repair a check</h3>
          <p className="quiet">ProdCaptain changes a check&apos;s command only when you confirm it.</p>
          <ul className="proposals">
            {view.proposals.map((p) => (
              <li key={p.check} data-proposal={p.check}>
                <code>{p.check}</code>: {p.text}
                {p.command ? (
                  <>
                    {' '}
                    Now <code>{p.from}</code>, new <code>{p.command}</code>. To confirm it: <code>prodcaptain setup --confirm={p.check}</code>
                  </>
                ) : null}
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </section>
  );
}
