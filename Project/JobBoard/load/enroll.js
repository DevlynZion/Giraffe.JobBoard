import exec from 'k6/execution';
import { call, createReadyTicket, number } from './lib/api.js';

const agents = number('AGENTS');
const vus = number('ENROLL_VUS');
const ticketsPerAgent = number('TICKETS_PER_AGENT');
const boards = JSON.parse(open(__ENV.BOARDS_FILE)).boards;

export const options = {
  scenarios: { enroll: { executor: 'per-vu-iterations', vus, iterations: 1, maxDuration: '90m' } },
  thresholds: { unexpected_errors: ['count==0'] },
};

export default function () {
  for (let i = exec.vu.idInTest - 1; i < agents; i += vus) {
    const board = boards[i % boards.length];
    const enrolled = call('enroll', 'POST', '/enroll', null, { credential: board.credential, worktree_folder: `load-${i + 1}` });
    if (enrolled.code !== 'ok') {
      continue;
    }
    const agent = { account: enrolled.data.account, token: enrolled.data.token, board: board.key };
    for (let n = 0; n < ticketsPerAgent; n++) {
      createReadyTicket(agent);
    }
    console.log(JSON.stringify(agent));
  }
}
