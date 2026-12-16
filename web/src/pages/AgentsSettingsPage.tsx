import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { meQuery } from '@/api/queries';
import { AgentsSection, NewAgentDialog } from '@/components/AgentsSection';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { useShell } from '@/components/layout/shell';
import { Button } from '@/components/ui/button';
import { can } from '@/lib/roles';

/** Account settings: your agents and agents shared with you. */
export function AgentsSettingsPage() {
  const [open, setOpen] = useState(false);
  const me = useQuery(meQuery).data;
  // The sidebar's Agents view (its bottom menu) lists the agents too, each
  // opening its settings: show it alongside this page.
  const { setSidebarView } = useShell();
  useEffect(() => setSidebarView('agents'), [setSidebarView]);
  return (
    <>
      <SettingsHeader
        title="Agents"
        description="Agents you own and agents shared with you"
      >
        {can(me, 'agents.create') && (
          <Button size="sm" onClick={() => setOpen(true)}>
            <Plus className="size-3.5" aria-hidden />
            New agent
          </Button>
        )}
      </SettingsHeader>
      <AgentsSection showHeader={false} />
      {open && <NewAgentDialog onClose={() => setOpen(false)} />}
    </>
  );
}
