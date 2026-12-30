// A project's checks as the operator confirms them (J1.4, J1b.3, issue 198):
// the checks a setup run found, at its checks.confirm park, and Add a check,
// for a run blocked because the profile requires none. Go found, validates
// and writes them; this draws each check's exact command, its timeout,
// whether a delivery must pass it and whether it needs the network, and
// sends what the operator confirmed.
import { useState } from 'react';
import type { Action, CheckDraft, ChecksPark, MainAction } from './protocol';
import type { Send } from './parts';
import { TriedList } from './Permissions';

/** A check with nothing filled in, required, as one added by hand is. */
const EMPTY: CheckDraft = { id: '', command: '', timeout_s: 600, required: true, network: false };

/** The check as Go takes it: its source is only where it was found. */
function plain(c: CheckDraft): CheckDraft {
  return { id: c.id.trim(), command: c.command, timeout_s: c.timeout_s, required: c.required, network: c.network };
}

/** One check's fields; onChange gets the whole check, onRemove takes it out. */
function CheckFields({ check, n, onChange, onRemove }: { check: CheckDraft; n: number; onChange: (c: CheckDraft) => void; onRemove?: () => void }) {
  return (
    <li className="check-draft" data-check={n}>
      <label>
        ID <input name="check-id" value={check.id} onChange={(e) => onChange({ ...check, id: e.target.value })} />
      </label>
      <label>
        Command <input name="check-command" className="mono" value={check.command} onChange={(e) => onChange({ ...check, command: e.target.value })} />
      </label>
      <label>
        Timeout (seconds){' '}
        <input name="check-timeout" type="number" min={1} value={check.timeout_s} onChange={(e) => onChange({ ...check, timeout_s: Number(e.target.value) })} />
      </label>
      <label>
        <input name="check-required" type="checkbox" checked={check.required} onChange={(e) => onChange({ ...check, required: e.target.checked })} /> Required
      </label>
      <label>
        <input name="check-network" type="checkbox" checked={check.network} onChange={(e) => onChange({ ...check, network: e.target.checked })} /> Needs the network
      </label>
      {check.source ? <span className="quiet check-source">Found in {check.source}</span> : null}
      {onRemove ? (
        <button className="check-remove" onClick={onRemove}>
          Remove
        </button>
      ) : null}
    </li>
  );
}

/**
 * The checks a setup run found, at its checks park: each one can be kept,
 * changed or removed, and more added; Confirm sends the list, which Go
 * checks and writes to the profile. None is never run before that.
 */
export function ChecksPanel({ park, answer, pending, send }: { park: ChecksPark; answer: Action; pending: boolean; send: Send }) {
  const [list, setList] = useState<CheckDraft[]>(park.candidates);
  const set = (i: number, c: CheckDraft) => setList(list.map((x, j) => (j === i ? c : x)));
  const confirm = () => send(answer.argv, { answer: JSON.stringify({ action: 'confirm', checks: list.map(plain) }) });
  return (
    <section className="form-panel checks-panel">
      <h3>The project's checks</h3>
      <p className="helper">
        {park.candidates.length > 0
          ? `Found in ${park.source}. Nothing is run or saved until you confirm. Keep, change or remove each one, or add one.`
          : `${park.source} found no check. Add the command that runs the project's tests, or confirm none.`}
      </p>
      {park.tried ? <TriedList tried={park.tried} /> : null}
      {park.problems.length > 0 ? (
        <ul className="checks-problems">
          {park.problems.map((p, i) => (
            <li key={i}>{p}</li>
          ))}
        </ul>
      ) : null}
      <ul className="check-drafts">
        {list.map((c, i) => (
          <CheckFields key={i} n={i} check={c} onChange={(x) => set(i, x)} onRemove={() => setList(list.filter((_, j) => j !== i))} />
        ))}
      </ul>
      {list.some((c) => c.required) ? null : <p className="helper checks-none">With no required check, no issue can be developed yet: you can add one later with Add a check.</p>}
      <div className="form-actions">
        <button className="add-check" disabled={pending} onClick={() => setList([...list, { ...EMPTY }])}>
          Add a check
        </button>
        <button className="primary" data-action="answer" data-reply="confirm" disabled={pending} onClick={confirm}>
          Confirm
        </button>
      </div>
    </section>
  );
}

/**
 * Add a check (J1.4): one check, prefilled with the one the project's last
 * setup run found; Save runs `prodcaptain profile add-check`, which writes it
 * and, for a run blocked for want of it, continues that run.
 */
export function AddCheckForm({ main, pending, send, onDone }: { main: MainAction; pending: boolean; send: Send; onDone: () => void }) {
  const [check, setCheck] = useState<CheckDraft>(main.check ?? { ...EMPTY });
  const save = () => {
    const params: Record<string, string> = {
      command: check.command,
      timeout: String(check.timeout_s),
      optional: String(!check.required),
      network: String(check.network),
      ...(main.params ?? {}),
    };
    send([...(main.argv ?? ['profile', 'add-check']), check.id.trim()], params);
    onDone();
  };
  return (
    <section className="form-panel add-check-form" aria-label="Add a check">
      <h3>Add a check</h3>
      <p className="helper">The exact command a delivery runs, in the project's folder. Go checks it before it saves it.</p>
      <ul className="check-drafts">
        <CheckFields n={0} check={check} onChange={setCheck} />
      </ul>
      <div className="form-actions">
        <button className="keep" onClick={onDone}>
          Cancel
        </button>
        <button className="primary save-check" disabled={pending || check.id.trim() === '' || check.command.trim() === ''} onClick={save}>
          Save the check
        </button>
      </div>
    </section>
  );
}

/** Whether a form park is the checks a setup run found. */
export function isChecksPark(data: unknown): data is ChecksPark {
  return typeof data === 'object' && data !== null && (data as { kind?: unknown }).kind === 'checks';
}
