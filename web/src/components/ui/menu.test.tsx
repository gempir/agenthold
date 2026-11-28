import { useState } from 'react';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it } from 'bun:test';
import { Menu, MenuItem } from './menu';

function Harness() {
  const [checked, setChecked] = useState(false);
  return (
    <div>
      <Menu
        trigger={({ open, toggle }) => (
          <button
            type="button"
            aria-haspopup="menu"
            aria-expanded={open}
            onClick={toggle}
          >
            Actions
          </button>
        )}
      >
        {(close) => (
          <>
            <MenuItem onClick={close}>First</MenuItem>
            <MenuItem disabled onClick={close}>
              Disabled
            </MenuItem>
            <MenuItem
              role="menuitemcheckbox"
              aria-checked={checked}
              onClick={() => setChecked((v) => !v)}
            >
              Toggle option
            </MenuItem>
            <MenuItem onClick={close}>Last</MenuItem>
          </>
        )}
      </Menu>
      <button type="button">After</button>
    </div>
  );
}

it('supports keyboard open, arrow/home/end navigation including menuitemcheckbox, Escape focus restore and Tab dismiss', async () => {
  const user = userEvent.setup();
  render(<Harness />);

  const trigger = screen.getByRole('button', { name: 'Actions' });
  trigger.focus();

  await user.keyboard('{ArrowDown}');
  expect(screen.getByRole('menu')).toBeVisible();
  expect(document.activeElement).toBe(
    screen.getByRole('menuitem', { name: 'First' }),
  );

  // ArrowDown skips the disabled item and visits menuitemcheckbox.
  await user.keyboard('{ArrowDown}');
  const checkbox = screen.getByRole('menuitemcheckbox', {
    name: 'Toggle option',
  });
  expect(document.activeElement).toBe(checkbox);
  expect(checkbox).toHaveAttribute('aria-checked', 'false');

  // Pressing Enter toggles the menuitemcheckbox without closing.
  await user.keyboard('{Enter}');
  expect(checkbox).toHaveAttribute('aria-checked', 'true');
  expect(screen.getByRole('menu')).toBeVisible();

  await user.keyboard('{End}');
  expect(document.activeElement).toBe(
    screen.getByRole('menuitem', { name: 'Last' }),
  );

  await user.keyboard('{ArrowDown}');
  expect(document.activeElement).toBe(
    screen.getByRole('menuitem', { name: 'First' }),
  );

  await user.keyboard('{ArrowUp}');
  expect(document.activeElement).toBe(
    screen.getByRole('menuitem', { name: 'Last' }),
  );

  await user.keyboard('{Home}');
  expect(document.activeElement).toBe(
    screen.getByRole('menuitem', { name: 'First' }),
  );

  // Escape closes and restores focus to trigger.
  await user.keyboard('{Escape}');
  expect(screen.queryByRole('menu')).toBeNull();
  expect(document.activeElement).toBe(trigger);

  // Reopen with Enter and dismiss with Tab.
  await user.keyboard('{Enter}');
  expect(screen.getByRole('menu')).toBeVisible();
  expect(document.activeElement).toBe(
    screen.getByRole('menuitem', { name: 'First' }),
  );

  await user.keyboard('{Tab}');
  expect(screen.queryByRole('menu')).toBeNull();
});
