// Pieces the screens share: a check's mark, a problem with its fix, a
// setting's editor, and the form of the values an action takes. Each sends only what a view model gave it.
import { createContext, useContext, useEffect, useState } from 'react';
import type { CheckResult, Param, Picked, Problem } from './protocol';

/**
 * Sends a CLI command's argv, with any parameter values, to the shim, and
 * returns the action's id, which its outcome comes back with.
 */
export type Send = (argv: string[], params?: Record<string, string>) => number;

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
            Fix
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
      <button type="submit" disabled={!changed}>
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
  const track: Send = (argv, params) => {
    const id = send(argv, params);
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
 * An optional value left empty is not sent.
 */
export function ParamsForm(props: {
  params: Param[];
  /** The ID of the action the button sends. */
  action: string;
  label: string;
  className?: string;
  disabled: boolean;
  onSubmit: (values: Record<string, string>) => void;
}) {
  const [values, setValues] = useState<Record<string, string>>(() => Object.fromEntries(props.params.map((p) => [p.name, p.default ?? ''])));
  return (
    <form
      className="params-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (props.disabled) {
          return;
        }
        const given: Record<string, string> = {};
        for (const p of props.params) {
          const v = values[p.name] ?? '';
          if (v !== '' || p.required) {
            given[p.name] = v;
          }
        }
        props.onSubmit(given);
      }}
    >
      {props.params.map((p) => (
        <ParamField key={p.name} param={p} value={values[p.name] ?? ''} onChange={(v) => setValues((old) => ({ ...old, [p.name]: v }))} />
      ))}
      <button className={props.className} data-action={props.action} type="submit" disabled={props.disabled}>
        {props.label}
      </button>
    </form>
  );
}

/** One value: a choice when Go lists them, else text, with its picker's list beside it. */
function ParamField({ param: p, value, onChange }: { param: Param; value: string; onChange: (v: string) => void }) {
  return (
    <div className="param">
      <label>
        <span className="setting-label">
          {p.name}
          {p.required ? ' (required)' : ''}
        </span>
        {p.choices ? (
          <select name={p.name} required={p.required} value={value} onChange={(e) => onChange(e.target.value)}>
            {p.default ? null : <option value="">{p.required ? 'Choose…' : 'not set'}</option>}
            {p.choices.map((c) => (
              <option key={c}>{c}</option>
            ))}
          </select>
        ) : (
          <input name={p.name} required={p.required} value={value} onChange={(e) => onChange(e.target.value)} />
        )}
      </label>
      {p.pick ? <Picker kind={p.pick} value={value} onChange={onChange} /> : null}
    </div>
  );
}

/** Lists the open issues or pull requests when asked, each picked by its number. */
function Picker({ kind, value, onChange }: { kind: string; value: string; onChange: (v: string) => void }) {
  const { lists, ask } = useContext(Pickers);
  const list = lists.get(kind);
  const items = typeof list === 'object' && 'items' in list ? list.items : undefined;
  return (
    <span className="picker">
      <button type="button" className="pick" disabled={list === 'reading'} onClick={() => ask(kind)}>
        {list === 'reading' ? 'Reading…' : `List open ${kind}`}
      </button>
      {items ? (
        <select aria-label={`Open ${kind}`} value={items.some((i) => String(i.number) === value) ? value : ''} onChange={(e) => onChange(e.target.value)}>
          <option value="">{items.length > 0 ? 'Pick one…' : `No open ${kind}`}</option>
          {items.map((i) => (
            <option key={i.number} value={String(i.number)}>
              #{i.number} {i.title}
            </option>
          ))}
        </select>
      ) : null}
      {typeof list === 'object' && 'failure' in list ? <span role="alert">{list.failure}</span> : null}
    </span>
  );
}
