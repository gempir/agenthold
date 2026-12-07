import { useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Globe, MonitorSmartphone } from 'lucide-react';
import { exposuresQuery } from '@/api/queries';
import { cn } from '@/lib/utils';
import { AppFrame } from './AppFrame';
import { SandboxBrowser } from './SandboxBrowser';

type Mode = 'app' | 'browser';

/**
 * The Preview tab: the machine's exposed ports live in a frame, and its
 * headless browser (for any port inside the machine, exposed or not) as a
 * screenshot you can click, type into and annotate for the composer.
 */
export function BrowserPane({
  agentId,
  canUse,
  composerKey,
  starting,
  onStart,
}: {
  agentId: string;
  canUse: boolean;
  /** Draft key annotations go to. */
  composerKey?: string;
  starting?: boolean;
  onStart?: () => void;
}) {
  const exposures = useQuery(exposuresQuery(agentId));
  const list = exposures.data?.exposures ?? [];
  const [picked, setPicked] = useState<Mode | null>(null);
  // Without exposures the sandbox browser is the useful view.
  const mode: Mode =
    picked ??
    (!canUse || list.length > 0 || exposures.isPending ? 'app' : 'browser');
  const [inspect, setInspect] = useState<string | null>(null);
  return (
    <div data-testid="browser-pane" className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-1 border-b px-2 py-1.5">
        <div
          role="tablist"
          aria-label="Preview mode"
          className="flex items-center gap-0.5 rounded-lg bg-muted p-0.5"
        >
          <ModeTab
            active={mode === 'app'}
            onClick={() => setPicked('app')}
            icon={<Globe className="size-3.5" aria-hidden />}
          >
            Live app
          </ModeTab>
          {canUse && (
            <ModeTab
              active={mode === 'browser'}
              onClick={() => setPicked('browser')}
              icon={<MonitorSmartphone className="size-3.5" aria-hidden />}
            >
              Sandbox browser
            </ModeTab>
          )}
        </div>
      </div>
      {mode === 'app' ? (
        <AppFrame
          exposures={list}
          loading={exposures.isPending}
          error={exposures.error}
          enabled={exposures.data?.enabled ?? true}
          canUse={canUse}
          onInspect={(url) => {
            setInspect(url);
            setPicked('browser');
          }}
        />
      ) : (
        <SandboxBrowser
          agentId={agentId}
          exposures={list}
          composerKey={composerKey}
          initialUrl={inspect}
          starting={starting}
          onStart={onStart}
        />
      )}
    </div>
  );
}

function ModeTab({
  active,
  onClick,
  icon,
  children,
}: {
  active: boolean;
  onClick: () => void;
  icon: ReactNode;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      role="tab"
      aria-selected={active}
      onClick={onClick}
      className={cn(
        'flex items-center gap-1.5 rounded-md px-2 py-1 text-xs',
        active
          ? 'bg-background font-medium text-foreground shadow-sm'
          : 'text-muted-foreground hover:text-foreground',
      )}
    >
      {icon}
      {children}
    </button>
  );
}
