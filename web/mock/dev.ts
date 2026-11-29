/** `bun run dev:mock`: the UI with live reload, on the mock backend. */
import { fileURLToPath } from 'node:url';
import { serveMock } from './server';

const api = serveMock(Number(process.env.MOCK_PORT ?? 0));
const vite = Bun.spawn(['bun', '--bun', 'vite', ...process.argv.slice(2)], {
  cwd: fileURLToPath(new URL('..', import.meta.url)),
  env: { ...process.env, AGENTHOLD_API_URL: api.url.origin },
  stdio: ['inherit', 'inherit', 'inherit'],
});
for (const sig of ['SIGINT', 'SIGTERM'] as const)
  process.on(sig, () => vite.kill(sig));
process.exit(await vite.exited);
