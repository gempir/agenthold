import { useEffect, useRef, useState } from 'react';
import { Crosshair, ExternalLink, RefreshCw } from 'lucide-react';
import { type Exposure } from '@/api/queries';
import { ErrorText, Loading } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';
import { type ViewportId, viewportSize } from './browserGeometry';
import { ViewportPicker } from './ViewportPicker';

const isHttp = (u: string) => /^https?:\/\//i.test(u);

/**
 * What the frame loads for a preview address: agenthold's own page around the
 * app, because this app's CSP does not allow framing other origins.
 */
const frameSrc = (url: string) =>
  `/api/v1/preview/frame?url=${encodeURIComponent(url)}`;

/** The exposed ports in a live frame. */
export function AppFrame({
  exposures,
  loading,
  error,
  enabled,
  canUse,
  onInspect,
}: {
  exposures: Exposure[];
  loading: boolean;
  error: unknown;
  enabled: boolean;
  canUse: boolean;
  onInspect: (url: string) => void;
}) {
  const [chosen, setChosen] = useState<string | null>(null);
  const current = exposures.find((e) => e.id === chosen) ?? exposures[0];
  // What the frame and the address bar show, for one exposure: a new
  // exposure shows its root.
  const base = current?.url ?? '';
  const [nav, setNav] = useState({ base, src: base, addr: base });
  const src = nav.base === base ? nav.src : base;
  const addr = nav.base === base ? nav.addr : base;
  const setSrc = (v: string) => setNav({ base, src: v, addr: v });
  const setAddr = (v: string) => setNav({ base, src, addr: v });
  const [reload, setReload] = useState(0);
  const [vp, setVp] = useState<ViewportId>('fill');
  const [rotated, setRotated] = useState(false);
  const frameBox = useRef<HTMLDivElement>(null);
  const [avail, setAvail] = useState<{ w: number; h: number } | null>(null);

  useEffect(() => {
    const el = frameBox.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(([entry]) =>
      setAvail({ w: entry.contentRect.width, h: entry.contentRect.height }),
    );
    ro.observe(el);
    return () => ro.disconnect();
  }, [current]);

  if (loading) return <Loading />;
  if (error)
    return (
      <div className="p-4">
        <ErrorText error={error} />
      </div>
    );
  if (!current)
    return (
      <div className="grid gap-2 p-4 text-sm text-muted-foreground">
        <p>
          {enabled
            ? 'No ports are exposed yet. Ask the agent to expose its dev server (expose_port), or expose one in the agent settings under Preview.'
            : 'Preview URLs are not enabled on this server.'}
        </p>
        {canUse && (
          <p>
            The sandbox browser opens any port inside the machine, exposed or
            not.
          </p>
        )}
      </div>
    );

  const size = viewportSize(vp, rotated);
  const scale =
    size && avail
      ? Math.min(1, avail.w / size.width, avail.h / size.height)
      : 1;
  const go = () => {
    const u = addr.trim();
    if (!u) return;
    const next = isHttp(u)
      ? u
      : new URL(u.replace(/^\/?/, '/'), current.url).toString();
    setSrc(next);
    setReload((n) => n + 1);
  };
  const path = (() => {
    try {
      const u = new URL(src);
      return u.pathname + u.search;
    } catch {
      return '/';
    }
  })();
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div
        role="list"
        aria-label="Exposed ports"
        className="flex shrink-0 flex-wrap gap-1 border-b px-2 py-1.5"
      >
        {exposures.map((e) => (
          <button
            key={e.id}
            type="button"
            role="listitem"
            aria-pressed={e.id === current.id}
            title={e.url}
            onClick={() => {
              setChosen(e.id);
              setReload((n) => n + 1);
            }}
            className={cn(
              'flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs',
              e.id === current.id
                ? 'border-primary/50 bg-primary/10 text-foreground'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            <span className="font-medium">{e.name}</span>
            <span className="font-mono tabular-nums">:{e.port}</span>
          </button>
        ))}
      </div>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          go();
        }}
        className="flex shrink-0 items-center gap-1 border-b px-2 py-1.5"
      >
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label="Reload"
          title="Reload"
          onClick={() => setReload((n) => n + 1)}
        >
          <RefreshCw className="size-3.5" />
        </Button>
        <input
          aria-label="Address"
          value={addr}
          onChange={(e) => setAddr(e.target.value)}
          onKeyDown={(e) => {
            // The form has no submit button: Enter goes there.
            if (e.key === 'Enter') {
              e.preventDefault();
              go();
            }
          }}
          className="h-7 min-w-0 flex-1 rounded-md border border-input bg-transparent px-2 font-mono text-xs"
        />
        <Button
          variant="ghost"
          size="icon-sm"
          asChild
          aria-label="Open in new tab"
          title="Open in new tab"
        >
          <a href={src} target="_blank" rel="noreferrer">
            <ExternalLink className="size-3.5" />
          </a>
        </Button>
        {canUse && (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label="Inspect in the sandbox browser"
            title="Inspect and annotate in the sandbox browser"
            onClick={() => onInspect(`http://localhost:${current.port}${path}`)}
          >
            <Crosshair className="size-3.5" />
          </Button>
        )}
        <ViewportPicker
          value={vp}
          rotated={rotated}
          allowFill
          onChange={(v) => {
            setVp(v);
            setRotated(false);
          }}
          onRotate={() => setRotated((r) => !r)}
        />
      </form>
      <div
        ref={frameBox}
        className={cn(
          'relative min-h-0 flex-1 overflow-hidden',
          size && 'bg-muted/40',
        )}
      >
        <div
          data-testid="app-frame"
          data-viewport={size ? `${size.width}x${size.height}` : 'fill'}
          className={cn(
            'origin-top-left bg-white',
            size ? 'absolute top-0 left-1/2 shadow-lg' : 'size-full',
          )}
          style={
            size
              ? {
                  width: size.width,
                  height: size.height,
                  transform: `translateX(-50%) scale(${scale})`,
                  transformOrigin: 'top center',
                }
              : undefined
          }
        >
          <iframe
            key={`${src}#${reload}`}
            title={`Live preview of ${current.name}`}
            src={frameSrc(src)}
            sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-modals allow-downloads"
            className="size-full border-0"
          />
        </div>
      </div>
      {size && (
        <p className="shrink-0 border-t border-divider px-2 py-1 text-2xs text-muted-foreground tabular-nums">
          {size.width}×{size.height} · {Math.round(scale * 100)}%
        </p>
      )}
    </div>
  );
}
