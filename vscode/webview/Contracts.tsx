// Contracts (ADR-017): the Contracts screen (J11.1, J11.2). It lists every
// contract document of the profile and each ADR, changed or not, as
// `prodcaptain contracts --json` gives them: each one's role, path, approval
// state with what it means, the open issues whose Contract refs cite it, and
// its own Review and approve, or the gate of a run that already approves it.
// Review and approve works for one document, a selection or all of them:
// each starts an approve-contracts run, whose contracts gate then shows here
// in place (ApprovalReview), and, for a run blocked on those documents,
// whether that run continued (J11.3). Go decides; this draws (P22).
import { useRef, useState } from 'react';
import type { Host } from './App';
import { ParkPanel, RunControls } from './Run';
import { contractsMain, NextStepBar, StatusPill, usePending } from './parts';
import type { Send } from './parts';
import type { ContractDoc, ContractsView, NextStep, Route, RunView } from './protocol';

/** Each approval state in plain words. */
export const STATES: Record<string, string> = {
  approved: 'Approved',
  changed: 'Changed since its approval',
  not_approved: 'Not approved',
  unknown: 'Unknown',
};

/**
 * The Contracts screen: the documents, the selection's Review and approve,
 * and Go's one main action. Its tone is never amber: nothing waits for the
 * operator until a run needs the approval, and then the run says so.
 */
export function ContractsScreen({ view, send: post, host }: { view: ContractsView; send: Send; host: Host }) {
  const [pending, send] = usePending(post);
  const [chosen, setChosen] = useState<ReadonlySet<string>>(new Set());
  // A document that left the selectable ones leaves the selection.
  const selection = view.documents.filter((d) => d.selectable && chosen.has(d.path)).map((d) => d.path);
  const main = view.main;
  const next: NextStep = {
    headline:
      view.problem !== undefined
        ? "The contracts can't be read"
        : !view.mapped
          ? 'No contract documents are mapped'
          : view.need === 0
            ? 'Every contract document is approved'
            : `${view.need} contract ${view.need === 1 ? 'document needs' : 'documents need'} approval`,
    line: view.line,
    tone: view.mapped && view.need === 0 ? 'done' : 'stopped',
    ...(main ? { main: { id: main.id, label: main.label, short: main.label } } : {}),
  };
  const toggle = (path: string) =>
    setChosen((c) => {
      const n = new Set(c);
      if (!n.delete(path)) {
        n.add(path);
      }
      return n;
    });
  return (
    <div className="contracts-screen">
      <header className="page-header">
        <div>
          <h1>Contracts</h1>
          <p className="subtitle">{view.project.repo ?? view.project.id}</p>
          {view.source ? (
            <p className="quiet contracts-source">
              The contracts are those of project <strong>{view.source.id}</strong> ({view.source.repo ?? view.source.worktree}): approve and change them there.
            </p>
          ) : null}
        </div>
      </header>
      <NextStepBar next={next} onMain={() => contractsMain(main, send, host.navigate, host.openProject)} mainDisabled={pending && !!main?.argv} />
      <div className="page">
        {view.citations_problem ? <p className="quiet citations-problem">The issues citing each document aren't shown: {view.citations_problem}</p> : null}
        {view.review && selection.length > 0 ? (
          <p className="contracts-selection">
            <button className="primary review-selected" disabled={pending} onClick={() => send(view.review!.argv, { [view.review!.param]: selection.join(',') })}>
              Review and approve {selection.length} selected {selection.length === 1 ? 'document' : 'documents'}
            </button>
          </p>
        ) : null}
        {view.documents.length === 0 ? (
          <p className="quiet no-contracts">{view.mapped ? 'The profile names no contract document.' : 'No contract document is mapped.'}</p>
        ) : (
          <ul className="list-card contract-docs">
            {view.documents.map((d) => (
              <ContractRow key={d.path} doc={d} chosen={chosen.has(d.path)} pending={pending} toggle={toggle} send={send} host={host} />
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}

/** One document: its selection box, role, path, state and what it means, its action, and the issues citing it. */
function ContractRow(props: { doc: ContractDoc; chosen: boolean; pending: boolean; toggle: (path: string) => void; send: Send; host: Host }) {
  const { doc: d, host } = props;
  const main = d.approval.main;
  return (
    <li className="contract-doc" data-path={d.path} data-state={d.state}>
      {d.selectable ? (
        <input type="checkbox" aria-label={`Select ${d.path}`} checked={props.chosen} onChange={() => props.toggle(d.path)} />
      ) : (
        <span className="checkbox-space" aria-hidden="true" />
      )}
      <div className="row-main">
        <p>
          <strong className="mono">{d.path}</strong> <span className="quiet">{d.role}</span>{' '}
          {d.worktree ? <span className="quiet contract-project">in {d.project}</span> : null}{' '}
          <span className={`pill approval-${d.state}`}>{STATES[d.state] ?? d.state}</span>
        </p>
        <p className="quiet approval-line">{d.approval.line ?? d.approval.problem ?? d.problem ?? ''}</p>
        {d.cited_by.length > 0 ? (
          <p className="cited-by">
            Cited by{' '}
            {d.cited_by.map((c, i) => (
              <span key={c.number}>
                {i > 0 ? ', ' : ''}
                <a href={c.url}>
                  #{c.number} {c.title}
                </a>
              </span>
            ))}
          </p>
        ) : null}
      </div>
      <div className="row-actions">
        {main ? (
          <button className="doc-main" data-main={main.id} disabled={props.pending && !!main.argv} onClick={() => contractsMain(main, props.send, host.navigate, host.openProject)}>
            {main.label}
          </button>
        ) : null}
        {d.open ? (
          <button className="open-document" onClick={() => host.openContract(d.path)}>
            Open document
          </button>
        ) : null}
      </div>
    </li>
  );
}

/**
 * An approve-contracts run where it was started: its contracts gate in
 * place, with its documents, their diff and Approve; once it passed, that
 * the documents are approved, and, for a blocked run it was started for,
 * whether that run continued (J11.3). The run's controls are above, as on
 * its own screen.
 */
export function ApprovalReview(props: { view: RunView; send: Send; host: Host; title: string; className: string; back: Route; backLabel: string; backClass: string; approved: string }) {
  const { view, host } = props;
  const [pending, send] = usePending(props.send);
  const side = useRef<HTMLDivElement>(null);
  const gate = view.park?.kind === 'approval' && view.gate !== undefined;
  const parked = view.graph.nodes.find((n) => n.id === view.park?.step);
  const main = view.next_step.main;
  const mainAction = main ? view.allowed.find((a) => a.id === main.id) : undefined;
  const onMain = () => {
    if (mainAction) {
      send(mainAction.argv);
    } else if (main) {
      side.current?.scrollIntoView?.({ block: 'nearest' });
      side.current?.focus();
    }
  };
  return (
    <div className={`${props.className}-screen`}>
      <header className="run-header">
        <div className="run-title">
          <h1>{props.title}</h1>
          <StatusPill status={view.display_status} />
        </div>
        <RunControls view={view} pending={pending} send={send} />
      </header>
      <NextStepBar next={view.next_step} onMain={onMain} mainDisabled={pending && !!mainAction} />
      <div className={`page ${props.className}`} ref={side} tabIndex={-1}>
        {gate ? (
          <ParkPanel view={view} main={parked?.main} pending={pending} send={send} host={host} />
        ) : (
          <p className="review-state">{view.status === 'completed' ? props.approved : `The review is ${view.status}${view.reason ? `: ${view.reason}` : '.'}`}</p>
        )}
        {view.continued ? (
          <p className="continued" data-continued={view.continued.continued}>
            {view.continued.line}{' '}
            {view.continued.for ? (
              <button className="open-continued" onClick={() => host.navigate({ screen: 'run', runId: view.continued!.for })}>
                Open run {view.continued.for}
              </button>
            ) : null}
          </p>
        ) : null}
        <p>
          <button className={props.backClass} onClick={() => host.navigate(props.back)}>
            {props.backLabel}
          </button>{' '}
          <button className="open-run" onClick={() => host.navigate({ screen: 'run', runId: view.run_id })}>
            Open the run
          </button>
        </p>
      </div>
    </div>
  );
}

/** An approve-contracts run on the Contracts screen (J11.2, J11.3). */
export function ContractsReview({ view, send, host }: { view: RunView; send: Send; host: Host }) {
  return (
    <ApprovalReview
      view={view}
      send={send}
      host={host}
      title="Review contract documents"
      className="contracts-review"
      back={{ screen: 'contracts' }}
      backLabel="Back to Contracts"
      backClass="back-to-contracts"
      approved="Approved: the documents are approved at this revision."
    />
  );
}
