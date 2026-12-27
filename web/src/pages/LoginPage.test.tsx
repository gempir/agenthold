import { stubGlobal } from '@/test-setup';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'bun:test';
import { mockApi, renderApp } from '@/test-utils';

import { safeRedirect } from './LoginPage';

it('rejects redirects that URL parsing would turn into external destinations', () => {
  for (const control of ['\t', '\n', '\r']) {
    expect(safeRedirect('/' + control + '/other.example')).toBe('/');
  }
  expect(safeRedirect('/agents?tab=files#top')).toBe('/agents?tab=files#top');
});

const providers = [
  { id: 'github', name: 'GitHub', type: 'github' },
  { id: 'kc', name: 'Keycloak', type: 'oidc' },
];

it('defaults redirect to / and rejects external redirects', async () => {
  mockApi({ 'GET /auth/providers': providers });
  renderApp('/login?redirect=https%3A%2F%2Fevil.example');
  expect(await screen.findByRole('link', { name: /GitHub/ })).toHaveAttribute(
    'href',
    '/api/v1/auth/login/github?redirect=%2F',
  );
});

it('signs in the local admin with username and password', async () => {
  const assign = vi.fn();
  stubGlobal('location', { ...globalThis.location, assign });
  const { calls } = mockApi({
    'GET /auth/providers': [
      { id: 'local', name: 'Username and password', type: 'local' },
      ...providers,
    ],
    'POST /auth/local': (req: { body: unknown }) =>
      (req.body as { password: string }).password === 'right'
        ? { status: 204 }
        : { status: 401, body: { error: 'wrong username or password' } },
  });
  renderApp('/login?redirect=%2Fa%2Fx');
  const user = userEvent.setup();
  await user.type(
    await screen.findByRole('textbox', { name: 'Username' }),
    'admin',
  );
  await user.type(screen.getByLabelText('Password'), 'wrong');
  await user.click(screen.getByRole('button', { name: 'Sign in' }));
  expect(
    await screen.findByText('wrong username or password'),
  ).toBeInTheDocument();
  expect(assign).not.toHaveBeenCalled();

  await user.clear(screen.getByLabelText('Password'));
  await user.type(screen.getByLabelText('Password'), 'right');
  await user.click(screen.getByRole('button', { name: 'Sign in' }));
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/a/x'));
  expect(
    calls.filter((c) => c.key === 'POST /auth/local').at(-1)?.body,
  ).toEqual({ username: 'admin', password: 'right' });
  // OIDC/GitHub buttons are still offered next to the form.
  expect(screen.getByRole('link', { name: /GitHub/ })).toBeInTheDocument();
});
