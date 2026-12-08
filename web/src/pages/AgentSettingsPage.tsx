import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useNavigate } from '@tanstack/react-router';
import { MessageSquare } from 'lucide-react';
import { agentQuery, type Agent } from '@/api/queries';
import { ActivityTab } from '@/components/ActivityTab';
import { AgentAvatar } from '@/components/AgentAvatar';
import { HarnessPanel } from '@/components/HarnessPanel';
import { MemorySection } from '@/components/MemorySection';
import { SkillsManager } from '@/components/skills/SkillsManager';
import { ServicesTab } from '@/components/ServicesTab';
import { SharingTab } from '@/components/SharingTab';
import { Loading } from '@/components/Spinner';
import { TriggersTab } from '@/components/TriggersTab';
import { Button } from '@/components/ui/button';
import {
  AgentControls,
  AgentDetails,
  AgentSettingsForm,
  DeleteAgent,
} from '@/components/agent/AgentControls';
import { CloneAgent, TemplateToggle } from '@/components/agent/CloneAgent';
import { MoveAgent } from '@/components/agent/MoveAgent';
import { AgentLoadError } from '@/components/agent/AgentLoadError';
import { AGENT_SECTIONS, type AgentSection } from '@/components/agent/sections';
import { StorageTab } from '@/components/agent/StorageTab';
import {
  SettingsHeader,
  SettingsLayout,
  SettingsNavItem,
} from '@/components/layout/SettingsLayout';
import { Crumb, CrumbSep, TopBar } from '@/components/layout/TopBar';
import { accessOf } from '@/pages/AgentPage';

/** Everything about an agent that is not a thread, one section at a time. */
export function AgentSettingsPage({
  agentId,
  tab = 'general',
}: {
  agentId: string;
  tab?: AgentSection;
}) {
  const q = useQuery(agentQuery(agentId));

  if (q.isPending)
    return (
      <>
        <TopBar />
        <Loading />
      </>
    );
  if (q.error)
    return (
      <>
        <TopBar />
        <AgentLoadError error={q.error} />
      </>
    );
  const a = q.data;
  const access = accessOf(a);
  const sections = AGENT_SECTIONS.filter((s) => s.show(access));
  const current = sections.find((s) => s.id === tab) ?? sections[0];

  return (
    <SettingsLayout
      navLabel="Agent settings"
      crumbs={
        <>
          <Crumb>
            <AgentAvatar name={a.name} state={a.state} className="size-4" />
            <Link
              to="/a/$agentId"
              params={{ agentId }}
              className="truncate hover:text-foreground"
            >
              {a.name}
            </Link>
          </Crumb>
          <CrumbSep />
          <Crumb current>Settings</Crumb>
        </>
      }
      actions={
        <Button
          asChild
          variant="ghost"
          size="sm"
          className="text-muted-foreground"
        >
          <Link to="/a/$agentId" params={{ agentId }}>
            <MessageSquare className="size-4" />
            Back to thread
          </Link>
        </Button>
      }
      nav={sections.map((s) => (
        <SettingsNavItem key={s.id} active={s.id === current.id}>
          <Link
            to="/a/$agentId/settings"
            params={{ agentId }}
            search={{ tab: s.id }}
          >
            <s.icon className="size-4 shrink-0" aria-hidden />
            {s.label}
          </Link>
        </SettingsNavItem>
      ))}
    >
      <SettingsHeader title={current.label} description={current.hint} />
      <Section agent={a} section={current.id} />
    </SettingsLayout>
  );
}

function Section({
  agent: a,
  section,
}: {
  agent: Agent;
  section: AgentSection;
}) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { canUse, isOwner } = accessOf(a);
  const setAgent = (n: Agent) => qc.setQueryData(['agents', a.id], n);
  switch (section) {
    case 'general':
      return (
        <div className="grid gap-6">
          <AgentControls agent={a} canUse={canUse} />
          <AgentDetails
            agent={a}
            className="rounded-lg border border-border bg-card p-4"
          />
          {isOwner && (
            <AgentSettingsForm key={a.updatedAt} agent={a} onSaved={setAgent} />
          )}
          {isOwner && <CloneAgent agent={a} />}
          {isOwner && <TemplateToggle agent={a} onSaved={setAgent} />}
          <MoveAgent agent={a} />
          {isOwner && <DeleteAgent agent={a} />}
        </div>
      );
    case 'harness':
      return <HarnessPanel agent={a} isOwner={isOwner} onSaved={setAgent} />;
    case 'memory':
      return <MemorySection scope="agent" agentId={a.id} canEdit={isOwner} />;
    case 'skills':
      return (
        <SkillsManager
          scope="agent"
          agentId={a.id}
          canEdit={isOwner}
          showInlineCreateButton
        />
      );
    case 'services':
      return <ServicesTab agentId={a.id} isOwner={isOwner} />;
    case 'storage':
      return <StorageTab agentId={a.id} canWrite={canUse} />;
    case 'triggers':
      return (
        <TriggersTab
          agentId={a.id}
          isOwner={isOwner}
          canUse={canUse}
          onOpenSession={(id) =>
            void navigate({
              to: '/a/$agentId',
              params: { agentId: a.id },
              search: { s: id },
            })
          }
        />
      );
    case 'sharing':
      return <SharingTab agentId={a.id} isOwner={isOwner} />;
    case 'activity':
      return isOwner ? <ActivityTab agentId={a.id} /> : null;
  }
}
