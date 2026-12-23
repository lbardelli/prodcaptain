// Settings (formerly Config): the connection to prodcaptain, the accounts, role
// defaults, models and budgets, as `prodcaptain config get --json` gives them,
// and the binary and live updates as the shim reports them. Each change is
// one `config set`, of a key the view names; Go checks the value. Signing in
// to an account runs the login action the view lists, which answers with the
// terminal to open. The connection's buttons are the shim's own commands.
import { useState } from 'react';
import type { Host } from './App';
import type { Connection, ConfigView } from './protocol';
import { Send, Setting } from './parts';

export function Settings({ view, send, host, connection }: { view: ConfigView; send: Send; host: Host; connection?: Connection }) {
  return (
    <div className="settings">
      <header className="page-header">
        <div>
          <h1>Settings</h1>
          <p className="subtitle">Accounts, the models each role uses, and budgets. Each change is saved as you make it.</p>
        </div>
      </header>
      <div className="page">
        <ConnectionPart connection={connection} host={host} />
        <Accounts accounts={view.accounts} send={send} />
        <Roles view={view} send={send} />
        <Models view={view} send={send} />
        <Budgets view={view} send={send} />
      </div>
    </div>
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

function Roles({ view, send }: { view: ConfigView; send: Send }) {
  const roles = grouped(view.keys, 'roles.');
  return (
    <section className="section roles">
      <h2>Role defaults</h2>
      {[...roles].map(([role, fields]) => (
        <div className="role" key={role} data-role={role}>
          <h3>{role}</h3>
          {fields.map((f) => {
            const value = view.roles?.[role]?.[f.field] ?? '';
            return <Setting key={`${f.key}=${value}`} label={f.field} settingKey={f.key} value={value} send={send} />;
          })}
        </div>
      ))}
    </section>
  );
}

function Budgets({ view, send }: { view: ConfigView; send: Send }) {
  const budgets = [...grouped(view.keys, 'budgets.').keys()];
  return (
    <section className="section budgets">
      <h2>Budgets</h2>
      {budgets.map((name) => {
        const n = view.budgets?.[name];
        const value = n === undefined ? '' : String(n);
        return <Setting key={`${name}=${value}`} label={name} settingKey={`budgets.${name}`} value={value} send={send} />;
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
