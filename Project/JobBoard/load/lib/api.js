import http from 'k6/http';
import exec from 'k6/execution';
import { sleep } from 'k6';
import { SharedArray } from 'k6/data';
import { Counter, Trend } from 'k6/metrics';

const base = `${__ENV.BASE_URL}/api/v1`;
const lostCodes = ['stale', 'taken_over', 'not_found', 'at_risk'];

const claimNextAnswer = new Trend('claim_next_answer', true);
const claimNextTotal = new Trend('claim_next_total', true);
const claims = new Counter('claims');
const claimNextNoWork = new Counter('claim_next_no_work');
const lostClaims = new Counter('lost_claims');
const unexpectedErrors = new Counter('unexpected_errors');
const connectionErrors = new Counter('connection_errors');
const rateLimited = new Counter('rate_limited');
export const agentsFinished = new Counter('agents_finished');

export const claimNextTarget = () => [`p(99)<${number('CLAIM_NEXT_P99_MS')}`];
export const description = 'A made-up ticket of the load test, about as long as a real one. '.repeat(24);

http.setResponseCallback(http.expectedStatuses(200, 201, 404, 409, 429));

export function loadAgents() {
  return new SharedArray('agents', () => open(__ENV.AGENTS_FILE).trim().split('\n').map((line) => JSON.parse(line)));
}

export function number(name) {
  const value = Number(__ENV[name]);
  if (!__ENV[name] || !Number.isFinite(value) || value < 0) {
    throw new Error(`${name} must be a number of 0 or more`);
  }
  return value;
}

export function between(low, high) {
  return low + Math.random() * (high - low);
}

export function requestKey() {
  return `${exec.vu.idInTest}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}

export function call(op, method, path, token, payload, options = {}) {
  const headers = { 'Content-Type': 'application/json' };
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  if (method !== 'GET') {
    headers['Idempotency-Key'] = requestKey();
  }
  const body = method === 'GET' ? null : JSON.stringify(payload || {});
  for (;;) {
    const res = http.request(method, base + path, body, { headers, tags: { name: op }, timeout: '100s' });
    if (res.status === 0) {
      connectionErrors.add(1, { op });
      sleep(between(0.5, 1.5));
      continue;
    }
    let answer;
    try {
      answer = res.json();
    } catch (_) {
      answer = {};
    }
    const code = res.status < 300 ? 'ok' : (answer.error && answer.error.code) || `status_${res.status}`;
    if (code === 'rate_limited') {
      rateLimited.add(1, { op });
      sleep(((answer.error.details && answer.error.details.retry_after_ms) || 1000) / 1000 + between(0, 0.5));
      continue;
    }
    if (code !== 'ok' && !(options.expected || []).includes(code)) {
      unexpectedErrors.add(1, { op, code });
      console.warn(`${op}: ${code} ${answer.error ? answer.error.message : ''}`);
    }
    return { code, data: answer.data, took: res.timings.duration };
  }
}

export function claimNext(agent) {
  const started = Date.now();
  const path = `/boards/${agent.board}/claim-next`;
  let got = call('claim-next', 'POST', path, agent.token, {}, { expected: ['no_work'] });
  claimNextAnswer.add(got.took, { board: agent.board });
  while (got.code === 'no_work') {
    claimNextNoWork.add(1);
    got = call('claim-next-waiting', 'POST', path, agent.token, { wait_ms: 30000 }, { expected: ['no_work'] });
  }
  if (got.code !== 'ok') {
    return null;
  }
  claimNextTotal.add(Date.now() - started);
  claims.add(1);
  return { ticket: got.data.ticket.id, session: got.data.session_id };
}

export function onHeldWork(op, method, path, agent, payload) {
  const got = call(op, method, path, agent.token, payload, { expected: lostCodes });
  if (got.code !== 'ok') {
    lostClaims.add(1, { op, code: got.code });
    console.warn(`lost claim: ${agent.account} ${op}: ${got.code}`);
    return false;
  }
  return true;
}

export function heartbeat(agent, held) {
  return onHeldWork('heartbeat', 'POST', `/sessions/${held.session}/heartbeat`, agent);
}

export function createReadyTicket(agent) {
  return call('create-ticket', 'POST', `/boards/${agent.board}/tickets`, agent.token, { title: `Load test work of ${agent.account}`, description, column: 'ready' });
}

export function commonThresholds(agents) {
  const zero = ['count==0'];
  return { lost_claims: zero, unexpected_errors: zero, agents_finished: [`count==${agents}`] };
}

export function everyAgentOnce(agents, seconds) {
  return { executor: 'per-vu-iterations', vus: agents, iterations: 1, maxDuration: `${Math.ceil(seconds)}s`, gracefulStop: '0s' };
}
