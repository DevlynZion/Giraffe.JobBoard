import exec from 'k6/execution';
import http from 'k6/http';
import { sleep } from 'k6';
import { Counter } from 'k6/metrics';
import { agentsFinished, between, call, claimNext, commonThresholds, everyAgentOnce, heartbeat, loadAgents, number } from './lib/api.js';

const agents = loadAgents();
const speed = number('CLOCK_SPEED');
const duration = number('DURATION_SECONDS');
const claimWithin = number('CLAIM_WITHIN_SECONDS');
const silent = number('SILENT_AGENTS');
const heartbeatEvery = (5 * 60) / speed;
const silentCheckAfter = (20 * 60) / speed;

const claimsKept = new Counter('claims_kept');
const silentKeptAfterOutage = new Counter('silent_kept_after_outage');
const silentStaleAfterGrace = new Counter('silent_stale_after_grace');

export const options = {
  scenarios: { outage: everyAgentOnce(agents.length, duration + 120) },
  thresholds: {
    ...commonThresholds(agents.length),
    claims_kept: [`count==${agents.length - silent}`],
    silent_kept_after_outage: [`count==${silent}`],
    silent_stale_after_grace: [`count==${silent}`],
  },
};

function up() {
  return http.get(`${__ENV.BASE_URL}/healthz`, { tags: { name: 'healthz' } }).status === 200;
}

function holds(agent, held) {
  const session = call('session', 'GET', `/sessions/${held.session}`, agent.token);
  const ticket = call('ticket', 'GET', `/tickets/${held.ticket}`, agent.token);
  const claim = ticket.data && ticket.data.claim;
  return { active: session.data && session.data.state === 'active' && claim && claim.holder === agent.account, reason: session.data && session.data.end_reason };
}

function stopWithTheOutage(agent, held) {
  while (up()) {
    sleep(1);
  }
  while (!up()) {
    sleep(1);
  }
  sleep(silentCheckAfter);
  if (holds(agent, held).active) {
    silentKeptAfterOutage.add(1);
  }
}

export default function () {
  const agent = agents[exec.vu.idInTest - 1];
  const end = exec.scenario.startTime + duration * 1000;
  sleep(between(0, claimWithin));
  const held = claimNext(agent);
  if (!held) {
    return;
  }
  if (exec.vu.idInTest <= silent) {
    stopWithTheOutage(agent, held);
    sleep(Math.max(0, end - Date.now()) / 1000);
    if (holds(agent, held).reason === 'stale') {
      silentStaleAfterGrace.add(1);
    }
  } else {
    let kept = true;
    while (kept && Date.now() < end) {
      sleep(heartbeatEvery * between(0.8, 1.2));
      kept = heartbeat(agent, held);
    }
    if (holds(agent, held).active) {
      claimsKept.add(1);
    }
  }
  agentsFinished.add(1);
}
