import exec from 'k6/execution';
import { sleep } from 'k6';
import { agentsFinished, between, call, claimNext, claimNextTarget, commonThresholds, createReadyTicket, everyAgentOnce, heartbeat, loadAgents, number, onHeldWork } from './lib/api.js';

const agents = loadAgents();
const ramp = number('RAMP_SECONDS');
const duration = number('DURATION_SECONDS');
const workMin = number('WORK_MIN_SECONDS');
const workMax = number('WORK_MAX_SECONDS');
const reviewMin = number('REVIEW_MIN_SECONDS');
const reviewMax = number('REVIEW_MAX_SECONDS');
const heartbeatEvery = number('HEARTBEAT_SECONDS');

const thresholds = commonThresholds(agents.length);
thresholds.claim_next_answer = claimNextTarget();
for (const board of new Set(agents.map((agent) => agent.board))) {
  thresholds[`claim_next_answer{board:${board}}`] = claimNextTarget();
}

export const options = {
  scenarios: { agents: everyAgentOnce(agents.length, duration + workMax + reviewMax + 120) },
  thresholds,
};

function work(agent, held, seconds) {
  let left = seconds;
  while (left > heartbeatEvery) {
    sleep(heartbeatEvery);
    left -= heartbeatEvery;
    if (!heartbeat(agent, held)) {
      return false;
    }
  }
  sleep(left);
  return true;
}

function reviewOne(agent) {
  const got = call('review-next', 'POST', `/boards/${agent.board}/review-next`, agent.token, { wait_ms: 10000 }, { expected: ['no_work'] });
  if (got.code !== 'ok') {
    return;
  }
  const held = { ticket: got.data.ticket.id, session: got.data.session_id };
  if (work(agent, held, between(reviewMin, reviewMax))) {
    onHeldWork('approve', 'POST', `/tickets/${held.ticket}/approve`, agent);
  }
}

export default function () {
  const agent = agents[exec.vu.idInTest - 1];
  const end = exec.scenario.startTime + duration * 1000;
  sleep(between(0, ramp));
  while (Date.now() < end) {
    const held = claimNext(agent);
    if (held && work(agent, held, between(workMin, workMax))) {
      onHeldWork('hand-over', 'POST', `/tickets/${held.ticket}/review`, agent);
    }
    reviewOne(agent);
    createReadyTicket(agent);
  }
  agentsFinished.add(1);
}
