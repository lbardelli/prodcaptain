// A project's permissions, on its first run (J1.8, issue 332): what its
// checks may use, what ProdCaptain may download into its own folders, and,
// for each mobile platform, where evidence can come from. Go offers the
// choices, checks the answer, writes it to the profile and tries each one;
// this draws them and sends the IDs the operator ticked.
import { useState } from 'react';
import type { Action, PermissionChoice, PermissionsPark, PermissionTrial } from './protocol';
import type { Send } from './parts';

const PLATFORM_NAMES: Record<string, string> = { ios: 'iOS', android: 'Android' };

const SOURCE_NAMES: Record<string, string> = {
  simulator: 'A simulator or emulator',
  device: 'A real device',
  hosted_ci: 'GitHub-hosted CI',
  person: 'A person',
};

/** One permission as a box to tick, with what it allows. */
function Choice({ choice, label, on, set }: { choice: PermissionChoice; label: string; on: boolean; set: (on: boolean) => void }) {
  return (
    <li data-permission={choice.id}>
      <label>
        <input name="permission" type="checkbox" value={choice.id} checked={on} onChange={(e) => set(e.target.checked)} /> {label}
      </label>
      <span className="quiet"> {choice.text}</span>
    </li>
  );
}

/**
 * The permissions form: nothing is ticked but what the profile allows
 * already. Give sends the ticked IDs, none included; Go writes them, then
 * the run tries each one and goes on to the checks.
 */
export function PermissionsPanel({ park, answer, pending, send }: { park: PermissionsPark; answer: Action; pending: boolean; send: Send }) {
  const [allowed, setAllowed] = useState<string[]>(park.allowed);
  const set = (id: string, on: boolean) => setAllowed(on ? [...allowed.filter((x) => x !== id), id] : allowed.filter((x) => x !== id));
  const give = () => send(answer.argv, { answer: JSON.stringify({ action: 'allow', allowed }) });
  const general = park.choices.filter((c) => c.group !== 'evidence');
  const platforms = [...new Set(park.choices.filter((c) => c.group === 'evidence').map((c) => c.platform ?? ''))];
  return (
    <section className="form-panel permissions-panel" aria-label="The project's permissions">
      <h3>The project&apos;s permissions</h3>
      <p className="helper">
        Asked once, on the project&apos;s first run. ProdCaptain tries each one you give, says what didn&apos;t work, and goes on. Nothing is allowed that you don&apos;t tick, and you
        can change each one later in Review setup.
      </p>
      <h4>What the checks may use, and what may be downloaded</h4>
      <ul className="permission-choices">
        {general.map((c) => (
          <Choice key={c.id} choice={c} label={c.id} on={allowed.includes(c.id)} set={(on) => set(c.id, on)} />
        ))}
      </ul>
      {platforms.map((platform) => (
        <div key={platform} className="permission-platform" data-platform={platform}>
          <h4>
            Where evidence for {PLATFORM_NAMES[platform] ?? platform} can come from
            {park.platforms.includes(platform) ? <span className="quiet"> (found in the project)</span> : null}
          </h4>
          <ul className="permission-choices">
            {park.choices
              .filter((c) => c.group === 'evidence' && c.platform === platform)
              .map((c) => (
                <Choice key={c.id} choice={c} label={SOURCE_NAMES[c.source ?? ''] ?? c.id} on={allowed.includes(c.id)} set={(on) => set(c.id, on)} />
              ))}
          </ul>
        </div>
      ))}
      <div className="form-actions">
        <button className="primary" data-action="answer" data-reply="allow" disabled={pending} onClick={give}>
          Give these permissions
        </button>
      </div>
    </section>
  );
}

/** What trying the permissions found, as the checks form shows it. */
export function TriedList({ tried }: { tried: PermissionTrial[] }) {
  if (tried.length === 0) {
    return null;
  }
  return (
    <div className="permissions-tried">
      <h4>Your permissions, as tried</h4>
      <ul>
        {tried.map((t) => (
          <li key={t.id} data-permission={t.id} data-works={String(t.works)}>
            <strong>{t.id}</strong>: {t.works ? 'works' : "doesn't work"}. {t.text}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** Whether a form park asks the project's permissions. */
export function isPermissionsPark(data: unknown): data is PermissionsPark {
  return typeof data === 'object' && data !== null && (data as { kind?: unknown }).kind === 'permissions';
}
