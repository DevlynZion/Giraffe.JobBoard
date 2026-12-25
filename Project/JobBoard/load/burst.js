import exec from 'k6/execution';
import { sleep } from 'k6';
import { agentsFinished, between, claimNext, claimNextTarget, commonThresholds, everyAgentOnce, heartbeat, loadAgents, number, onHeldWork } from './lib/api.js';

const agents = loadAgents();
const rounds = number('BURST_ROUNDS');
const gap = number('BURST_GAP_SECONDS');
const warmUp = 10;

export const options = {
  scenarios: { burst: everyAgentOnce(agents.length, warmUp + gap * (rounds + 1) + 120) },
  thresholds: { ...commonThresholds(agents.length), claim_next_answer: claimNextTarget() },
};

export default function () {
  const agent = agents[exec.vu.idInTest - 1];
  for (let round = 0; round < rounds; round++) {
    const start = exec.scenario.startTime + (warmUp + round * gap) * 1000;
    sleep(Math.max(0, start - Date.now()) / 1000);
    const held = claimNext(agent);
    if (held && heartbeat(agent, held)) {
      sleep(between(gap / 4, gap / 2));
      onHeldWork('release', 'POST', `/tickets/${held.ticket}/release`, agent, { to: 'ready' });
    }
  }
  agentsFinished.add(1);
}
