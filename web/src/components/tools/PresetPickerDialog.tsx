import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import {
  ChevronRight,
  Download,
  Loader2,
  Plug,
  Plus,
  SlidersHorizontal,
  Terminal,
} from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { cliPresetsQuery, type CLIPreset } from '@/api/queries';
import { ErrorText, Loading } from '@/components/Spinner';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import {
  authModeLabel,
  isQuickInstallable,
  presetToToolInput,
  type ToolKind,
} from './toolInput';

export function PresetPickerDialog({
  open,
  onOpenChange,
  scope,
  initialKind = 'cli',
  existingSlugs = [],
  onPickPreset,
  onQuickInstalled,
  onBlank,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  scope: 'org' | 'personal';
  initialKind?: ToolKind;
  existingSlugs?: string[];
  onPickPreset: (preset: CLIPreset, kind: ToolKind) => void;
  onQuickInstalled: () => Promise<void>;
  onBlank: (kind: ToolKind) => void;
}) {
  const presets = useQuery({ ...cliPresetsQuery, enabled: open });
  const [kind, setKind] = useState<ToolKind>(initialKind);
  const [prevInitial, setPrevInitial] = useState(initialKind);
  const [prevOpen, setPrevOpen] = useState(open);

  if (open !== prevOpen || initialKind !== prevInitial) {
    setPrevOpen(open);
    setPrevInitial(initialKind);
    if (open) {
      setKind(initialKind);
    }
  }

  const [installingId, setInstallingId] = useState<string | null>(null);
  const quickInstallMut = useMutation({
    mutationFn: async (p: CLIPreset) => {
      setInstallingId(p.id);
      const body = presetToToolInput(p, scope);
      if (scope === 'personal') {
        return unwrap(api.POST('/me/clis', { body }));
      }
      return unwrap(api.POST('/cli-tools', { body }));
    },
    onSuccess: async () => {
      setInstallingId(null);
      await onQuickInstalled();
      onOpenChange(false);
    },
    onError: () => {
      setInstallingId(null);
    },
  });

  const installedSet = new Set(existingSlugs.map((s) => s.toLowerCase()));
  const allPresets = presets.data ?? [];
  const cliPresets = allPresets.filter(
    (p) => !p.config.mcp && p.category !== 'Custom',
  );
  const mcpPresets = allPresets.filter((p) => !!p.config.mcp);
  const visible = kind === 'mcp' ? mcpPresets : cliPresets;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-xl">
        <DialogHeader>
          <DialogTitle>
            {kind === 'mcp'
              ? scope === 'personal'
                ? 'Add an MCP server'
                : 'Add an organization MCP server'
              : scope === 'personal'
                ? 'Add a CLI tool'
                : 'Add an organization CLI tool'}
          </DialogTitle>
          <DialogDescription>
            {kind === 'mcp'
              ? 'Connect a remote HTTP or local stdio MCP server for your agent sessions.'
              : scope === 'personal'
                ? 'Install a CLI into your sandboxes. An admin can promote it to the organization later.'
                : 'Install a CLI into the shared layer for everyone in your organization.'}
          </DialogDescription>
        </DialogHeader>

        <div
          role="tablist"
          aria-label="Tool type"
          className="grid grid-cols-2 gap-1 rounded-lg bg-muted/60 p-1"
        >
          <button
            type="button"
            role="tab"
            aria-selected={kind === 'cli'}
            onClick={() => setKind('cli')}
            className={`flex items-center justify-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${
              kind === 'cli'
                ? 'bg-card text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            <Terminal className="size-3.5" />
            CLI tools
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={kind === 'mcp'}
            onClick={() => setKind('mcp')}
            className={`flex items-center justify-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors ${
              kind === 'mcp'
                ? 'bg-card text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            <Plug className="size-3.5" />
            MCP servers
          </button>
        </div>

        <div className="grid max-h-[56vh] gap-2 overflow-y-auto py-0.5">
          {presets.isPending && <Loading />}
          <ErrorText error={presets.error ?? quickInstallMut.error} />
          {visible.map((p) => {
            const alreadyInstalled = installedSet.has(p.slug.toLowerCase());
            const canQuickInstall =
              !alreadyInstalled && isQuickInstallable(p, scope);
            const isInstalling =
              quickInstallMut.isPending && installingId === p.id;

            if (canQuickInstall) {
              return (
                <div
                  key={p.id}
                  className="flex flex-col gap-2.5 rounded-lg border border-border bg-card p-3.5 sm:flex-row sm:items-center"
                >
                  <div className="grid min-w-0 flex-1 gap-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-sm font-medium">{p.name}</span>
                      <Badge variant="outline" className="text-2xs">
                        {authModeLabel(p.config.auth.mode)}
                      </Badge>
                    </div>
                    <p className="text-xs text-muted-foreground">
                      {p.description}
                    </p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={quickInstallMut.isPending}
                      onClick={() => onPickPreset(p, kind)}
                    >
                      <SlidersHorizontal className="size-3.5" />
                      Customize
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      disabled={quickInstallMut.isPending}
                      onClick={() => quickInstallMut.mutate(p)}
                    >
                      {isInstalling ? (
                        <Loader2 className="size-3.5 animate-spin" />
                      ) : (
                        <Download className="size-3.5" />
                      )}
                      Install
                    </Button>
                  </div>
                </div>
              );
            }

            return (
              <button
                key={p.id}
                type="button"
                onClick={() => onPickPreset(p, kind)}
                className="flex items-center justify-between gap-3 rounded-lg border border-border bg-card p-3.5 text-left transition-colors hover:bg-hover"
              >
                <div className="grid min-w-0 flex-1 gap-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="text-sm font-medium">{p.name}</span>
                    {alreadyInstalled && (
                      <Badge variant="soft" tone="success" className="text-2xs">
                        Installed
                      </Badge>
                    )}
                    {p.config.mcp && (
                      <Badge variant="soft" className="text-2xs">
                        {p.config.mcp.transport === 'http'
                          ? 'Remote HTTP'
                          : 'Local stdio'}
                      </Badge>
                    )}
                    <Badge variant="outline" className="text-2xs">
                      {authModeLabel(p.config.auth.mode)}
                    </Badge>
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {p.description}
                  </p>
                </div>
                <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
              </button>
            );
          })}
        </div>

        <DialogFooter className="flex-row items-center justify-between sm:justify-between">
          <span className="text-xs text-muted-foreground">
            {kind === 'mcp'
              ? 'Need something else?'
              : 'Installing a different CLI?'}
          </span>
          <Button variant="outline" size="sm" onClick={() => onBlank(kind)}>
            <Plus className="size-3.5" />
            {kind === 'mcp' ? 'Custom MCP server' : 'Custom CLI'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
