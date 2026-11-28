import { useState } from 'react';
import { Plus } from 'lucide-react';
import { AgentsSection, NewAgentDialog } from '@/components/AgentsSection';
import { SecretsPanel } from '@/components/SecretsPanel';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { Button } from '@/components/ui/button';

/** Account settings: your agents and agents shared with you. */
export function AgentsSettingsPage() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <SettingsHeader
        title="Agents"
        description="Agents you own and agents shared with you"
      >
        <Button size="sm" onClick={() => setOpen(true)}>
          <Plus className="size-3.5" aria-hidden />
          New agent
        </Button>
      </SettingsHeader>
      <AgentsSection showHeader={false} />
      {open && <NewAgentDialog onClose={() => setOpen(false)} />}
    </>
  );
}

/** Account settings: your secrets, attachable to agents you own. */
export function SecretsSettingsPage() {
  return (
    <>
      <SettingsHeader
        title="Secrets"
        description="Credentials the egress proxy injects for your agents"
      />
      <SecretsPanel />
    </>
  );
}
