// The box of an interactive step (ADR-019): the questions its agent asks,
// each with its options and a place for the operator's own words, or its
// proposal to finish, which the operator accepts or asks to change. The
// answers given earlier in the step can be changed: the new answer goes to
// the agent with the next reply. Every reply is one `prodcaptain answer` with
// the action Go allows; an answer is input, never an approval.
import { useId, useState } from 'react';
import type { Action } from './protocol';
import type { Send } from './parts';

/** One answer a question suggests. */
export interface AskOption {
  label: string;
  description?: string;
}

/** One question of the step's pause, as the agent asked it. */
export interface AskQuestion {
  question: string;
  header?: string;
  options: AskOption[];
  multiSelect?: boolean;
}

/** A question the step asked earlier, and its latest answer. */
export interface AskAnswered {
  question: string;
  answer: string;
  via: string;
  revised?: boolean;
}

/** What the run parks with at an interactive step's pause in the box. */
export interface AskPark {
  kind: 'step';
  step: string;
  n: number;
  questions?: AskQuestion[];
  summary?: string;
  answered: AskAnswered[];
}

/** Whether a form park's data is an interactive step's pause. */
export function isAskPark(data: unknown): data is AskPark {
  return typeof data === 'object' && data !== null && (data as { kind?: unknown }).kind === 'step';
}

/** A question's answer as the operator builds it: the options picked, and their own words. */
interface Draft {
  picked: string[];
  own: string;
}

const EMPTY: Draft = { picked: [], own: '' };

/** The answer a draft gives: a picked option, or the operator's own words; for a multiple choice, each joined with commas. */
function answerOf(q: AskQuestion, d: Draft): string {
  const own = d.own.trim();
  if (q.multiSelect) {
    return [...d.picked, ...(own ? [own] : [])].join(', ');
  }
  return own !== '' ? own : (d.picked[0] ?? '');
}

/** A Markdown table's row: its cells. */
function cells(line: string): string[] {
  return line
    .trim()
    .replace(/^\|/, '')
    .replace(/\|$/, '')
    .split('|')
    .map((c) => c.trim());
}

const SEPARATOR = /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$/;

/** The parts of a long text: paragraphs, and the Markdown tables in it. */
function blocks(text: string): ({ kind: 'text'; text: string } | { kind: 'table'; head: string[]; rows: string[][] })[] {
  const lines = text.split('\n');
  const out: ({ kind: 'text'; text: string } | { kind: 'table'; head: string[]; rows: string[][] })[] = [];
  let para: string[] = [];
  const flush = () => {
    if (para.join('').trim() !== '') {
      out.push({ kind: 'text', text: para.join('\n').trim() });
    }
    para = [];
  };
  for (let i = 0; i < lines.length; i++) {
    if (lines[i].trim().startsWith('|') && i + 1 < lines.length && SEPARATOR.test(lines[i + 1])) {
      flush();
      const head = cells(lines[i]);
      const rows: string[][] = [];
      i += 2;
      while (i < lines.length && lines[i].trim().startsWith('|')) {
        rows.push(cells(lines[i]));
        i++;
      }
      i--;
      out.push({ kind: 'table', head, rows });
      continue;
    }
    para.push(lines[i]);
  }
  flush();
  return out;
}

/**
 * A long text, such as a question with a table or a proposed text, readable
 * in a narrow panel: its lines kept, and each table in a region that
 * scrolls on its own and takes the keyboard's focus.
 */
export function LongText({ text, label }: { text: string; label: string }) {
  // Tables are numbered among the tables only, for their names.
  let tables = 0;
  return (
    <div className="ask-text">
      {blocks(text).map((b, i) =>
        b.kind === 'text' ? (
          <p key={i} className="ask-para">
            {b.text}
          </p>
        ) : (
          <div key={i} className="ask-table" role="region" tabIndex={0} aria-label={`${label}: table ${++tables}`}>
            <table>
              <thead>
                <tr>
                  {b.head.map((h, j) => (
                    <th key={j} scope="col">
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {b.rows.map((r, j) => (
                  <tr key={j}>
                    {r.map((c, k) => (
                      <td key={k}>{c}</td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ),
      )}
    </div>
  );
}

/** One question: its text, its options with their descriptions, and the operator's own answer. */
function QuestionField({ q, index, draft, setDraft }: { q: AskQuestion; index: number; draft: Draft; setDraft: (d: Draft) => void }) {
  const id = useId();
  const name = `ask-${id}`;
  const ownId = `${id}-own`;
  const toggle = (label: string) =>
    setDraft(
      q.multiSelect
        ? { ...draft, picked: draft.picked.includes(label) ? draft.picked.filter((l) => l !== label) : [...draft.picked, label] }
        : { picked: [label], own: '' },
    );
  return (
    <fieldset className="ask-question" data-question={q.question}>
      <legend>{q.header ? q.header : `Question ${index + 1}`}</legend>
      <LongText text={q.question} label={q.header ?? `Question ${index + 1}`} />
      {q.multiSelect ? <p className="helper">Pick each that applies, and add your own if you like.</p> : null}
      <div className="ask-options">
        {q.options.map((o, i) => (
          <label key={o.label} className="ask-option">
            <input
              type={q.multiSelect ? 'checkbox' : 'radio'}
              name={name}
              value={o.label}
              checked={draft.picked.includes(o.label) && (q.multiSelect || draft.own.trim() === '')}
              aria-describedby={o.description ? `${id}-d${i}` : undefined}
              onChange={() => toggle(o.label)}
            />{' '}
            <span className="ask-label">{o.label}</span>
            {o.description ? (
              <span id={`${id}-d${i}`} className="ask-description quiet">
                {o.description}
              </span>
            ) : null}
          </label>
        ))}
      </div>
      <label htmlFor={ownId} className="ask-own-label">
        {q.multiSelect ? 'Add your own' : 'Or answer in your own words'}
      </label>
      <textarea
        id={ownId}
        name="ask-own"
        value={draft.own}
        onChange={(e) => setDraft(q.multiSelect ? { ...draft, own: e.target.value } : { picked: e.target.value.trim() === '' ? draft.picked : [], own: e.target.value })}
      />
    </fieldset>
  );
}

/**
 * The answers given earlier in the step. Change opens a box for a new
 * answer, which goes to the agent with the next reply.
 */
function Earlier({ answered, revised, setRevised }: { answered: AskAnswered[]; revised: Record<string, string>; setRevised: (r: Record<string, string>) => void }) {
  if (answered.length === 0) {
    return null;
  }
  return (
    <details className="ask-earlier">
      <summary>Earlier answers in this step ({answered.length})</summary>
      <ul>
        {answered.map((a) => {
          const editing = Object.prototype.hasOwnProperty.call(revised, a.question);
          return (
            <li key={a.question} data-earlier={a.question}>
              <LongText text={a.question} label="Earlier question" />
              <p className="ask-earlier-answer">
                <strong>{a.revised ? 'Your changed answer:' : 'Your answer:'}</strong> {a.answer}
                {a.via === 'terminal' ? <span className="quiet"> (in a terminal)</span> : null}
              </p>
              {editing ? (
                <>
                  <textarea aria-label={`New answer to: ${a.question}`} value={revised[a.question]} onChange={(e) => setRevised({ ...revised, [a.question]: e.target.value })} />
                  <button
                    type="button"
                    onClick={() => {
                      const next = { ...revised };
                      delete next[a.question];
                      setRevised(next);
                    }}
                  >
                    Keep the answer
                  </button>
                </>
              ) : (
                <button type="button" data-change={a.question} onClick={() => setRevised({ ...revised, [a.question]: a.answer })}>
                  Change this answer
                </button>
              )}
            </li>
          );
        })}
      </ul>
      {Object.keys(revised).length > 0 ? <p className="helper">Your new answers go to the agent with your next reply.</p> : null}
    </details>
  );
}

/** The new answers to earlier questions that differ from what was answered. */
function changes(answered: AskAnswered[], revised: Record<string, string>): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const a of answered) {
    const v = revised[a.question];
    if (v !== undefined && v.trim() !== '' && v.trim() !== a.answer) {
      out[a.question] = v.trim();
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

/** The box of an interactive step's pause: its questions, or its proposal to finish. */
export function AskPanel({ park, answer, pending, send }: { park: AskPark; answer: Action; pending: boolean; send: Send }) {
  const questions = park.questions ?? [];
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [revised, setRevised] = useState<Record<string, string>>({});
  const [change, setChange] = useState('');
  const reply = (body: Record<string, unknown>) => {
    const rev = changes(park.answered, revised);
    send(answer.argv, { answer: JSON.stringify(rev ? { ...body, revised: rev } : body) });
  };
  const draft = (q: AskQuestion) => drafts[q.question] ?? EMPTY;
  if (questions.length === 0) {
    const revising = changes(park.answered, revised) !== undefined;
    return (
      <section className="ask-panel" aria-label={`Step ${park.step} proposes to finish`} data-ask="finish">
        <h3>{park.step} proposes to finish</h3>
        <LongText text={park.summary ?? ''} label="The agent's summary" />
        <p className="helper">Accept ends the step. It is not an approval of the contracts.</p>
        <div className="form-actions">
          <button data-action="answer" data-reply="accept" disabled={pending || revising} onClick={() => reply({ action: 'accept' })}>
            Accept
          </button>
        </div>
        {revising ? <p className="helper">You changed an earlier answer: ask for a change, so the agent gets it.</p> : null}
        <label htmlFor="ask-change" className="ask-own-label">
          Ask for a change
        </label>
        <textarea id="ask-change" name="ask-change" value={change} onChange={(e) => setChange(e.target.value)} />
        <div className="form-actions">
          <button data-action="answer" data-reply="change" disabled={pending || change.trim() === ''} onClick={() => reply({ action: 'change', text: change.trim() })}>
            Ask for this change
          </button>
        </div>
        <Earlier answered={park.answered} revised={revised} setRevised={setRevised} />
      </section>
    );
  }
  const answers = Object.fromEntries(questions.map((q) => [q.question, answerOf(q, draft(q))]));
  const ready = questions.every((q) => answers[q.question].trim() !== '');
  return (
    <section className="ask-panel" aria-label={`Step ${park.step} asks`} data-ask="questions">
      <h3>{questions.length === 1 ? `${park.step} asks` : `${park.step} asks ${questions.length} questions`}</h3>
      {questions.map((q, i) => (
        <QuestionField key={q.question} q={q} index={i} draft={draft(q)} setDraft={(d) => setDrafts({ ...drafts, [q.question]: d })} />
      ))}
      <div className="form-actions">
        <button data-action="answer" data-reply="answer" disabled={pending || !ready} onClick={() => reply({ action: 'answer', answers })}>
          {questions.length === 1 ? 'Answer' : 'Send the answers'}
        </button>
      </div>
      <Earlier answered={park.answered} revised={revised} setRevised={setRevised} />
    </section>
  );
}
