// The question a form.ask park asks (SA, Human input): its suggestions, a box
// for the operator's own words, and the questions still open. Its buttons
// send only the answer action Go allows, with the reply as its one value.
import { useState } from 'react';
import type { Action } from './protocol';
import type { Send } from './parts';

/** What form.ask parks with: the question, the suggestions to pick from, and the questions still open. */
export interface FormPark {
  n: number;
  question: string;
  options: string[];
  open_questions: string[];
}

/**
 * Answer, Back and Skip, each one `prodcaptain answer` with its reply. With
 * done, the option of that text, when the question offers it, is a Done
 * button instead of a suggestion: it answers with that option.
 */
export function FormPanel({ form, answer, pending, send, done }: { form: FormPark; answer: Action; pending: boolean; send: Send; done?: string }) {
  const [text, setText] = useState('');
  const reply = (action: string, value?: string) => send(answer.argv, { answer: JSON.stringify(value === undefined ? { action } : { action, text: value }) });
  const finish = done !== undefined && form.options.includes(done) ? done : undefined;
  const options = form.options.filter((o) => o !== finish);
  return (
    <section className="form-panel">
      <h3>Question {form.n}</h3>
      <p className="form-question">{form.question}</p>
      {options.length > 0 ? (
        <div className="form-options">
          {options.map((o) => (
            <label key={o}>
              <input type="radio" name="form-option" value={o} checked={text === o} onChange={() => setText(o)} /> {o}
            </label>
          ))}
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
    </section>
  );
}
