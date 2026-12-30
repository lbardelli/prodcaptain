// The question a form.ask park asks (architecture, Human input): its suggestions, a box
// for the operator's own words, and the questions still open. Its buttons
// send only the answer action Go allows, with the reply as its one value.
import { useState } from 'react';
import type { Action } from './protocol';
import type { Send } from './parts';

/** An item of the draft an answer may take out, by its ID. */
export interface FormItem {
  id: string;
  label: string;
}

/**
 * What form.ask parks with: the question, the suggestions to pick from, and
 * the questions still open. With multiple, the question takes a list, one
 * entry per line, and several suggestions can be picked; each of single is
 * still a whole answer on its own. Removable are the items Remove takes out.
 */
export interface FormPark {
  n: number;
  question: string;
  options: string[];
  open_questions: string[];
  multiple?: boolean;
  single?: string[];
  removable?: FormItem[];
}

/** The answer's entries, one per non-blank line. */
function entries(text: string): string[] {
  return text
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l !== '');
}

/**
 * Answer, Back, Skip and Remove, each one `prodcaptain answer` with its reply.
 * With done, the option of that text, when the question offers it, is a Done
 * button instead of a suggestion: it answers with that option. In a list
 * question, each suggestion picked is one line of the answer, which the
 * operator can change and add to.
 */
export function FormPanel({ form, answer, pending, send, done }: { form: FormPark; answer: Action; pending: boolean; send: Send; done?: string }) {
  const [text, setText] = useState('');
  const [removing, setRemoving] = useState('');
  const reply = (action: string, value?: string) => send(answer.argv, { answer: JSON.stringify(value === undefined ? { action } : { action, text: value }) });
  const finish = done !== undefined && form.options.includes(done) ? done : undefined;
  const options = form.options.filter((o) => o !== finish);
  const single = form.single ?? [];
  const removable = form.removable ?? [];
  const lines = entries(text);
  // A suggestion toggles its own line; it replaces an answer that is a whole one, such as Don't know.
  const toggle = (o: string) => {
    if (lines.includes(o)) {
      setText(lines.filter((l) => l !== o).join('\n'));
    } else {
      setText(lines.length === 0 || single.includes(text.trim()) ? o : [...lines, o].join('\n'));
    }
  };
  return (
    <section className="form-panel">
      <h3>Question {form.n}</h3>
      <p className="form-question">{form.question}</p>
      {options.length > 0 ? (
        <div className="form-options">
          {form.multiple ? <p className="helper">Pick each that applies; each is one line of your answer, which you can change.</p> : null}
          {options.map((o) =>
            form.multiple && !single.includes(o) ? (
              <label key={o}>
                <input type="checkbox" name="form-option" value={o} checked={lines.includes(o)} onChange={() => toggle(o)} /> {o}
              </label>
            ) : (
              <label key={o}>
                <input type="radio" name="form-option" value={o} checked={text === o} onChange={() => setText(o)} /> {o}
              </label>
            ),
          )}
        </div>
      ) : null}
      <textarea name="form-text" aria-label="Your answer" value={text} onChange={(e) => setText(e.target.value)} />
      {form.open_questions.length > 0 ? (
        <>
          <h4>Still open</h4>
          <ul className="form-open">
            {form.open_questions.map((q, i) => (
              <li key={i}>{q}</li>
            ))}
          </ul>
        </>
      ) : null}
      <div className="form-actions">
        <button data-action="answer" data-reply="answer" disabled={pending || text.trim() === ''} onClick={() => reply('answer', text)}>
          Answer
        </button>
        <button data-action="answer" data-reply="back" disabled={pending} onClick={() => reply('back')}>
          Back
        </button>
        <button data-action="answer" data-reply="skip" disabled={pending} onClick={() => reply('skip')}>
          Skip
        </button>
        {finish !== undefined ? (
          <button data-action="answer" data-reply="done" disabled={pending} onClick={() => reply('answer', finish)}>
            Done
          </button>
        ) : null}
      </div>
      {removable.length > 0 ? (
        <div className="form-remove">
          <select name="form-remove" aria-label="Remove from the draft" value={removing} onChange={(e) => setRemoving(e.target.value)}>
            <option value="">Remove from the draft…</option>
            {removable.map((it) => (
              <option key={it.id} value={it.id}>
                {it.label}
              </option>
            ))}
          </select>
          <button data-action="answer" data-reply="remove" disabled={pending || removing === ''} onClick={() => reply('remove', removing)}>
            Remove
          </button>
        </div>
      ) : null}
    </section>
  );
}
