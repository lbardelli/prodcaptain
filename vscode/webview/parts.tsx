// Pieces the screens share: a check's mark, a problem with its fix, and a
// setting's editor. Each sends only what a view model gave it.
import { createContext, useContext, useEffect, useState } from 'react';
import type { CheckResult, Problem } from './protocol';

/** Sends a CLI command's argv, with any parameter values, to the shim. */
export type Send = (argv: string[], params?: Record<string, string>) => void;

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

/** The latest outcome of an action the webview sent: its number, and whether it succeeded. */
export interface Outcome {
  seq: number;
  ok: boolean;
}

export const ActionOutcome = createContext<Outcome>({ seq: 0, ok: false });

/**
 * One setting's editor: its value, and Save once it changes, which runs
 * `config set <key> -- <value>`. An empty value removes the setting. The
 * value shown is the snapshot's: a snapshot with another value gives a fresh
 * editor, and once a save succeeds the editor shows the snapshot's value
 * again, also when the save left that value as it was. A refused save keeps
 * the draft, to correct.
 */
export function Setting({ label, settingKey, value, send }: { label: string; settingKey: string; value: string; send: Send }) {
  const outcome = useContext(ActionOutcome);
  const [draft, setDraft] = useState(value);
  // The outcome number when this editor saved, until the next outcome.
  const [savedAt, setSavedAt] = useState<number>();
  useEffect(() => {
    if (savedAt !== undefined && outcome.seq > savedAt) {
      if (outcome.ok) {
        setDraft(value);
      }
      setSavedAt(undefined);
    }
  }, [outcome, savedAt, value]);
  const changed = draft !== value;
  return (
    <form
      className="setting"
      data-key={settingKey}
      onSubmit={(e) => {
        e.preventDefault();
        if (changed) {
          setSavedAt(outcome.seq);
          send(['config', 'set', settingKey, '--', draft]);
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
