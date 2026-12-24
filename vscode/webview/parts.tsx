// The design system's shared components (ADR-017): the status pill, the
// next-step bar, the confirmation for what can't be undone, the setup problem
// card, a field with its error, and the pieces the screens share: a check's
// mark, a problem with its fix, a setting's editor, and the form of the
// values an action takes. Each sends only what a view model gave it, and
// draws only what Go decided: a status, a main action, why an action waits.
import { createContext, useContext, useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import type { CheckResult, DisplayStatus, GateScreen, NextStep, Param, Picked, Problem, Route, StartRoute } from './protocol';

/** The words of each display status (J5.1). */
const STATUS_WORDS: Record<DisplayStatus, string> = {
  waiting: 'Waiting for you',
  running: 'Running',
  stopped: 'Stopped',
  failed: 'Failed',
  completed: 'Completed',
  abandoned: 'Abandoned',
};

/** A run's display status as a pill: amber only when it is the operator's turn. */
export function StatusPill({ status }: { status: DisplayStatus }) {
  return (
    <span className={`pill pill-${status}`} data-status={status}>
      {STATUS_WORDS[status] ?? status}
    </span>
  );
}

/** The icon of a tone: ! for the operator's turn, … working, ✕ a problem, ❚❚ stopped, ✓ done. */
const TONE_ICONS: Record<string, string> = { attention: '!', working: '…', problem: '✕', stopped: '❚❚', done: '✓' };

export function ToneIcon({ tone }: { tone: string }) {
  return (
    <span className={`icon icon-${tone}`} aria-hidden="true">
      {TONE_ICONS[tone] ?? '•'}
    </span>
  );
}

/**
 * The screen that a project opened for an action shows first (issue 182):
 * Feature intake's Start a run, with the goal the action carries, so it isn't
 * typed again there; for a review of its contracts, its Contracts screen,
 * for the run the review continues when it names one, so that its main
 * action is that run's review. None for any other workflow.
 */
export function startThere(workflow: string | undefined, values: Record<string, string> | undefined): StartRoute | undefined {
  if (workflow === 'approve-contracts') {
    return values?.for ? { screen: 'contracts', for: values.for } : { screen: 'contracts' };
  }
  return workflow === 'feature-intake' ? { screen: 'start', workflow, values: values ?? {} } : undefined;
}

/**
 * Carries out a main action Go chose that is no run control and no place on
 * the Run screen: Review and approve, which runs its command with its params
 * (approve-contracts, J9.7, J11.3); Open its gate, which opens the run that
 * already waits at a gate on the screen Go names; and the contract setup,
 * which opens Start a run on its workflow, prefilled, or, when the contracts
 * are another project's, that project (issue 182). False for any other.
 */
export function contractsMain(
  main: { id: string; argv?: string[]; params?: Record<string, string>; run_id?: string; screen?: GateScreen; workflow?: string; worktree?: string } | undefined,
  send: (argv: string[], params?: Record<string, string>) => unknown,
  navigate: (route: Route) => void,
  openProject?: (worktree: string, start?: StartRoute) => void,
): boolean {
  if (!main) {
    return false;
  }
  if (main.id === 'setup' && main.workflow) {
    if (main.worktree) {
      openProject?.(main.worktree, startThere(main.workflow, main.params));
    } else {
      navigate({ screen: 'start', workflow: main.workflow, values: main.params ?? {} });
    }
    return true;
  }
  // Save the contracts (issue 191) starts its hidden workflow, as a review does.
  if ((main.id === 'approve_contracts' || main.id === 'review' || main.id === 'save_contracts') && main.argv) {
    send(main.argv, main.params);
    return true;
  }
  if (main.id === 'open_gate' && main.run_id) {
    navigate({ screen: main.screen ?? 'run', runId: main.run_id });
    return true;
  }
  return false;
}

/**
 * The next-step bar: Go's sentence and line, and its one main button, which
 * onMain carries out. A running run has no main button: it's working.
 * children are the bar's other buttons, such as Stop.
 */
export function NextStepBar(props: { next: NextStep; onMain?: () => void; mainDisabled?: boolean; short?: boolean; children?: ReactNode }) {
  const { next } = props;
  const main = next.main;
  return (
    <section className={`next-step tone-${next.tone}`} aria-label="Next step">
      <ToneIcon tone={next.tone} />
      <div className="next-step-text">
        <p className="next-step-headline">{next.headline}</p>
        {props.short ? null : <p className="next-step-line">{next.line}</p>}
      </div>
      <div className="next-step-actions">
        {props.children}
        {main ? (
          main.url ? (
            <a className="button primary main-action" data-main={main.id} href={main.url}>
              {props.short ? main.short : main.label}
            </a>
          ) : (
            <button className="primary main-action" data-main={main.id} disabled={props.mainDisabled} onClick={props.onMain}>
              {props.short ? main.short : main.label}
            </button>
          )
        ) : null}
      </div>
    </section>
  );
}

/**
 * The confirmation for an action that can't be undone: what happens, the
 * reversible way out, Keep it, and the danger button that goes ahead.
 */
export function ConfirmDialog(props: { title: string; body: string; yes: string; action: string; onYes: () => void; onKeep: () => void; disabled?: boolean }) {
  return (
    <div className="dialog-backdrop">
      <div className="dialog" role="dialog" aria-modal="true" aria-labelledby="confirm-title">
        <h2 id="confirm-title">{props.title}</h2>
        <p>{props.body}</p>
        <div className="dialog-actions">
          <button className="keep" autoFocus onClick={props.onKeep}>
            Keep it
          </button>
          <button className={`danger-filled confirm-${props.action}`} data-action={props.action} disabled={props.disabled} onClick={props.onYes}>
            {props.yes}
          </button>
        </div>
      </div>
    </div>
  );
}

/** A setup problem: what is wrong, how to fix it, and the buttons that do. */
export function SetupProblem({ title, line, children }: { title: string; line?: string; children?: ReactNode }) {
  return (
    <section className="card setup-problem" role="status">
      <h3>{title}</h3>
      {line ? <p className="quiet">{line}</p> : null}
      {children ? <div className="row-actions">{children}</div> : null}
    </section>
  );
}

/** A button Go may not allow now: disabled, it says when it becomes available. */
export function GatedButton(props: {
  id: string;
  label: string;
  allowed: boolean;
  why?: string;
  disabled?: boolean;
  className?: string;
  onClick: () => void;
}) {
  const reason = props.allowed ? undefined : props.why;
  return (
    <button
      className={props.className ?? `action-${props.id}`}
      data-action={props.id}
      disabled={!props.allowed || props.disabled}
      title={reason}
      aria-description={reason}
      onClick={props.onClick}
    >
      {props.label}
    </button>
  );
}

/** A parameter's name as a field label: "base_branch" is "Base branch". */
export function fieldName(name: string): string {
  const words = name.replace(/[_-]+/g, ' ');
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/**
 * Sends a CLI command's argv, with any parameter values, to the shim, and
 * returns the action's id, which its outcome comes back with. A setup
 * workflow's run may name the workspace folder it runs in.
 */
export type Send = (argv: string[], params?: Record<string, string>, folder?: string) => number;

/** The mark of a check's status, as doctor gives it. */
const MARKS: Record<string, string> = { ok: '✓', problem: '✗', warning: '!', skipped: '–' };

export function Mark({ status }: { status: string }) {
  return (
    <span className={`mark mark-${status}`} aria-label={status}>
      {MARKS[status] ?? '?'}
    </span>
  );
}

/**
 * A problem and its fix. A fix that Go gives as a command is a button that
 * runs exactly that command; any other fix is text for the operator to follow.
 */
export function ProblemItem({ problem, send }: { problem: Problem; send: Send }) {
  return (
    <li className="problem">
      <span className="problem-message">{problem.message}</span>
      <span className="problem-fix">
        Fix: <code>{problem.fix}</code>
        {problem.action && problem.action.length > 0 ? (
          <button className="fix-action" onClick={() => send(problem.action!)}>
            {problem.label ?? 'Fix it'}
          </button>
        ) : null}
      </span>
    </li>
  );
}

/** A check, as ✓, ✗, ! or –, with its summary and each problem's fix. */
export function Check({ check, send }: { check: CheckResult; send: Send }) {
  return (
    <li className={`check check-${check.status}`} data-check={check.id}>
      <Mark status={check.status} /> <span className="check-id">{check.id}</span>: {check.summary}
      {check.problems.length > 0 ? (
        <ul className="problems">
          {check.problems.map((p, i) => (
            <ProblemItem key={i} problem={p} send={send} />
          ))}
        </ul>
      ) : null}
    </li>
  );
}

/** The outcome of each action the shim has answered, by the action's id: whether it succeeded. */
export const ActionOutcomes = createContext<ReadonlyMap<number, boolean>>(new Map());

/**
 * One setting's editor: its value, and Save once it changes, which runs
 * `config set <key> -- <value>`. An empty value removes the setting. The
 * value shown is the snapshot's: a snapshot with another value gives a fresh
 * editor, and once a save succeeds the editor shows the snapshot's value
 * again, also when the save left that value as it was. A refused save keeps
 * the draft, to correct.
 */
export function Setting({ label, settingKey, value, send }: { label: string; settingKey: string; value: string; send: Send }) {
  const outcomes = useContext(ActionOutcomes);
  const [draft, setDraft] = useState(value);
  // The id of this editor's save, until its own outcome comes back; any
  // other action's outcome leaves the editor as it is.
  const [saving, setSaving] = useState<number>();
  useEffect(() => {
    const ok = saving === undefined ? undefined : outcomes.get(saving);
    if (ok !== undefined) {
      if (ok) {
        setDraft(value);
      }
      setSaving(undefined);
    }
  }, [outcomes, saving, value]);
  const changed = draft !== value;
  return (
    <form
      className="setting"
      data-key={settingKey}
      onSubmit={(e) => {
        e.preventDefault();
        if (changed) {
          setSaving(send(['config', 'set', settingKey, '--', draft]));
        }
      }}
    >
      <label>
        <span className="setting-label">{label}</span>
        <input value={draft} placeholder="not set" onChange={(e) => setDraft(e.target.value)} />
      </label>
      <button type="submit" disabled={!changed} title={changed ? undefined : 'Save becomes available when you change the value.'}>
        Save
      </button>
    </form>
  );
}

/**
 * Sends one action at a time: pending holds from an action sent until its own
 * outcome, so a second click can't start a second run.
 */
export function usePending(send: Send): [boolean, Send] {
  const outcomes = useContext(ActionOutcomes);
  const [last, setLast] = useState<number>();
  const track: Send = (argv, params, folder) => {
    const id = send(argv, params, folder);
    setLast(id);
    return id;
  };
  return [last !== undefined && !outcomes.has(last), track];
}

/** A picker's list: asked for, read, or why it could not be. */
export type PickerList = 'reading' | { items: Picked[] } | { failure: string };

/** The pickers' lists by kind, and how to ask for one. */
export const Pickers = createContext<{ lists: ReadonlyMap<string, PickerList>; ask: (kind: string) => void }>({
  lists: new Map(),
  ask: () => undefined,
});

/**
 * The values an action takes, one field each, and the button that sends them.
 * An optional value left empty is not sent. A required value left empty, or
 * a number field holding anything else, says what to type, and nothing is
 * sent.
 */
export function ParamsForm(props: {
  params: Param[];
  /** The ID of the action the button sends. */
  action: string;
  label: string;
  className?: string;
  disabled: boolean;
  onSubmit: (values: Record<string, string>) => void;
  /** A line under the button. */
  helper?: string;
  /** Values the form starts with in place of the defaults, as a run's hand-off gives them. */
  initial?: Record<string, string>;
}) {
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(props.params.map((p) => [p.name, props.initial?.[p.name] ?? p.default ?? ''])),
  );
  const [errors, setErrors] = useState<Record<string, string>>({});
  return (
    <form
      className="params-form"
      noValidate
      onSubmit={(e) => {
        e.preventDefault();
        if (props.disabled) {
          return;
        }
        const found: Record<string, string> = {};
        const given: Record<string, string> = {};
        for (const p of props.params) {
          const v = (values[p.name] ?? '').trim() === '' ? '' : (values[p.name] ?? '');
          if (v === '' && p.required) {
            found[p.name] = p.hint ?? `Type a value for ${fieldName(p.name).toLowerCase()}.`;
          } else if (v !== '' && p.format === 'number' && !/^[0-9]+$/.test(v.trim())) {
            found[p.name] = p.hint ?? 'Type a whole number.';
          }
          if (v !== '' || p.required) {
            given[p.name] = p.format === 'number' ? v.trim() : v;
          }
        }
        setErrors(found);
        if (Object.keys(found).length === 0) {
          props.onSubmit(given);
        }
      }}
    >
      {props.params.map((p) => (
        <ParamField
          key={p.name}
          param={p}
          value={values[p.name] ?? ''}
          error={errors[p.name]}
          onChange={(v) => {
            setValues((old) => ({ ...old, [p.name]: v }));
            setErrors((old) => {
              const { [p.name]: _gone, ...rest } = old;
              return rest;
            });
          }}
        />
      ))}
      <button className={`primary wide ${props.className ?? ''}`} data-action={props.action} type="submit" disabled={props.disabled}>
        {props.label}
      </button>
      {props.helper ? <p className="helper">{props.helper}</p> : null}
    </form>
  );
}

/**
 * One value: a choice when Go lists them, else text, with its picker's list
 * beside it. Its label says whether it is required, and an error what to type.
 */
function ParamField({ param: p, value, error, onChange }: { param: Param; value: string; error?: string; onChange: (v: string) => void }) {
  const id = `param-${p.name}`;
  return (
    <div className={`field param${error ? ' has-error' : ''}`}>
      <label className="field-label" htmlFor={id}>
        {fieldName(p.name)} <span className="quiet">{p.required ? 'required' : 'optional'}</span>
      </label>
      <div className="field-row">
        {p.choices ? (
          <select id={id} name={p.name} value={value} aria-invalid={error ? true : undefined} onChange={(e) => onChange(e.target.value)}>
            {p.default ? null : <option value="">{p.required ? 'Choose…' : 'not set'}</option>}
            {p.choices.map((c) => (
              <option key={c}>{c}</option>
            ))}
          </select>
        ) : (
          <input id={id} name={p.name} value={value} aria-invalid={error ? true : undefined} onChange={(e) => onChange(e.target.value)} />
        )}
      </div>
      {p.pick ? <Picker kind={p.pick} value={value} onChange={onChange} /> : null}
      {error ? (
        <p className="field-error" role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}

/** Lists the open issues or pull requests when asked, each picked by its number. */
function Picker({ kind, value, onChange }: { kind: string; value: string; onChange: (v: string) => void }) {
  const { lists, ask } = useContext(Pickers);
  const list = lists.get(kind);
  const items = typeof list === 'object' && 'items' in list ? list.items : undefined;
  const what = kind === 'prs' ? 'pull requests' : kind;
  return (
    <div className="picker field-row">
      {items ? (
        <select aria-label={`Open ${what}`} value={items.some((i) => String(i.number) === value) ? value : ''} onChange={(e) => onChange(e.target.value)}>
          <option value="">{items.length > 0 ? 'Pick one…' : `No open ${what}`}</option>
          {items.map((i) => (
            <option key={i.number} value={String(i.number)}>
              #{i.number} {i.title}
            </option>
          ))}
        </select>
      ) : null}
      <button type="button" className="pick" disabled={list === 'reading'} onClick={() => ask(kind)}>
        {list === 'reading' ? 'Reading…' : items ? 'Read again' : `List open ${what}`}
      </button>
      {items ? <span className="helper picked-note">Open {what}, read from GitHub just now.</span> : null}
      {typeof list === 'object' && 'failure' in list ? <span role="alert">{list.failure}</span> : null}
    </div>
  );
}
