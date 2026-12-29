// A stand-in for Claude Code in the integration tests, as .vscode-test.mjs
// installs it: it is signed in, refuses every sign-in, and as a read-only
// role answers one done handoff once the file <work>/finish exists. An
// interactive step that asks in the box (ADR-019) asks one question, its
// first turn deferred as the question tool's hook has it, and its next turn
// proposes to finish. Each launch adds a line to <work>/launches, the model
// it was given, if any. WORK is set above by the install.
const { appendFileSync, existsSync } = require('node:fs');
const { join } = require('node:path');

const say = (o) => console.log(JSON.stringify(o));
const args = process.argv.slice(2);
if (args[0] === '--version') {
  console.log('2.1.332 (Claude Code)');
} else if (args[0] === 'auth' && args[1] === 'status') {
  say({ loggedIn: true, authMethod: 'claude.ai' });
} else if (args[0] === 'auth') {
  process.exitCode = 1;
} else if (args.includes('--permission-prompt-tool')) {
  appendFileSync(join(WORK, 'launches'), `${args[args.indexOf('--model') + 1 || args.length] ?? ''}\n`);
  const session = args[args.indexOf('--resume') + 1 || args.indexOf('--session-id') + 1];
  say({ type: 'system', subtype: 'init', session_id: session });
  if (args.includes('--resume')) {
    say({ type: 'result', subtype: 'success', is_error: false, stop_reason: 'end_turn', session_id: session, result: 'I wrote the brief.' });
  } else {
    const questions = [{ question: 'Who uses it?', header: 'Users', options: [{ label: 'Operators', description: 'People who run it' }, { label: 'Reviewers' }] }];
    say({ type: 'result', subtype: 'success', is_error: false, stop_reason: 'tool_deferred', session_id: session, deferred_tool_use: { id: 'toolu_1', name: 'AskUserQuestion', input: { questions } } });
  }
} else {
  appendFileSync(join(WORK, 'launches'), `${args[args.indexOf('--model') + 1 || args.length] ?? ''}\n`);
  const waiting = setInterval(() => {
    if (!existsSync(join(WORK, 'finish'))) {
      return;
    }
    clearInterval(waiting);
    say({ type: 'system', subtype: 'init', session_id: 'ro', tools: ['Read', 'Grep', 'Glob', 'StructuredOutput'] });
    say({
      type: 'result',
      subtype: 'success',
      result: 'done',
      structured_output: {
        status: 'done',
        reason: null,
        summary: 'Read the code.',
        addressed_ids: [],
        db_changes: [],
        operator_actions: [],
        assumptions: [],
        follow_ups: [],
        guide_disposition: { status: 'not_needed', detail: 'read only' },
        production_evidence: [],
        release_checks_due: [],
        unfixed_problems: [],
        criteria_not_confirmed: [],
        review: null,
      },
    });
  }, 50);
}
