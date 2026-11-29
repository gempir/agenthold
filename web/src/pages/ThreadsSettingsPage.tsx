import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '@/api/client';
import { mySettingsQuery } from '@/api/queries';
import { ErrorText, Loading } from '@/components/Spinner';
import { GuideEditor } from '@/components/GuideEditor';
import { SettingsHeader } from '@/components/layout/SettingsLayout';
import { Select } from '@/components/ui/select';
import { useFollowUpMode } from '@/lib/followUpPref';

const PRESETS = [1, 2, 3, 7, 14, 30, 90];

const daysLabel = (d: number) =>
  d === 0 ? 'Never' : d === 1 ? 'After 1 day' : `After ${d} days`;

export function ThreadsSettingsPage() {
  const [followUpMode, setFollowUpMode] = useFollowUpMode();
  const qc = useQueryClient();
  const settings = useQuery(mySettingsQuery);
  const save = useMutation({
    mutationFn: (threadAutoSettleDays: number) =>
      unwrap(api.PUT('/me/settings', { body: { threadAutoSettleDays } })),
    onSuccess: (s) => qc.setQueryData(mySettingsQuery.queryKey, s),
  });
  const current = settings.data?.threadAutoSettleDays;
  const options = [0, ...PRESETS];
  if (current != null && !options.includes(current)) options.push(current);
  options.sort((a, b) => a - b);

  return (
    <>
      <SettingsHeader
        title="Threads"
        description="A settled thread is done: it moves out of the active list into Settled, and a new message makes it active again. You, people you share an agent with, and the agent itself can settle threads."
      />
      <div className="grid gap-6">
        <section className="grid gap-2">
          <label className="grid max-w-xs gap-1.5 text-sm font-medium">
            Default follow-up action
            <Select
              value={followUpMode}
              onChange={(e) =>
                setFollowUpMode(e.target.value === 'steer' ? 'steer' : 'queue')
              }
              aria-describedby="follow-up-action-description"
            >
              <option value="queue">Queue</option>
              <option value="steer">Steer</option>
            </Select>
          </label>
          <p
            id="follow-up-action-description"
            className="text-xs text-muted-foreground"
          >
            While a turn is running, Queue sends your message after the turn
            finishes and Steer interrupts the turn to send it now.
            Cmd/Ctrl+Enter uses the other action. This preference is saved in
            this browser.
          </p>
        </section>
        {settings.isPending ? (
          <Loading />
        ) : (
          <section className="grid gap-2">
            <label className="grid max-w-xs gap-1.5 text-sm font-medium">
              Settle idle threads
              <Select
                value={current ?? 3}
                disabled={save.isPending || settings.isError}
                onChange={(e) => save.mutate(Number(e.target.value))}
              >
                {options.map((d) => (
                  <option key={d} value={d}>
                    {daysLabel(d)}
                    {d === 3 ? ' (default)' : ''}
                  </option>
                ))}
              </Select>
            </label>
            <p className="text-xs text-muted-foreground">
              Threads of the agents you own settle themselves after this long
              without a new message. It applies to every thread of your agents,
              also those that people you share them with started; their own
              setting applies to their agents.
            </p>
            {save.isSuccess && (
              <p role="status" className="text-xs text-success">
                Saved.
              </p>
            )}
          </section>
        )}
        <ErrorText error={settings.error ?? save.error} />
        {settings.data && (
          <>
            <GuideEditor
              field="projectGuide"
              title="AGENTS.md of project threads"
              description="Written into the workspace of every project thread you start. Variables: {{name}}, {{description}}, {{layout}}, {{workflow}}, {{instructions}} and {{repo_guides}}, which imports each repository's own AGENTS.md."
              value={settings.data.projectGuide ?? ''}
              fallback={settings.data.defaultProjectGuide ?? ''}
            />
            <GuideEditor
              field="homeGuide"
              title="AGENTS.md of an agent's home"
              description="Written into the home of your agents (/home/agent) for threads outside any project. Keep it short; an AGENTS.md there that you wrote yourself is left alone."
              value={settings.data.homeGuide ?? ''}
              fallback={settings.data.defaultHomeGuide ?? ''}
            />
          </>
        )}
      </div>
    </>
  );
}
