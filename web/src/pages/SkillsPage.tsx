import { useQuery } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { meQuery } from '@/api/queries';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { SkillsManager } from '@/components/skills/SkillsManager';
import { Loading } from '@/components/Spinner';
import { Button } from '@/components/ui/button';

/** Administration page for organization-wide global skills, skills.sh browsing, and public GitHub installs. */
export function SkillsPage() {
  const me = useQuery(meQuery);

  if (me.isPending) return <Loading />;

  const isAdmin = !!me.data?.admin;

  return (
    <SkillsManager
      scope="global"
      canEdit={isAdmin}
      renderHeader={(openNew) => (
        <SettingsHeader
          title="Skills"
          description="Global agent skills synced automatically to every agent in the organization across Claude Code, Codex, OpenCode, and Antigravity."
        >
          {isAdmin && (
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" onClick={openNew}>
                <Plus className="size-3.5" />
                New skill
              </Button>
            </div>
          )}
        </SettingsHeader>
      )}
    />
  );
}
