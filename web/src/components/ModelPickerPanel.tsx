import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import {
  Check,
  Download,
  Loader2,
  RefreshCw,
  Search,
  Settings,
  Star,
} from 'lucide-react';
import { BrandIcon, HarnessIcon } from '@/components/HarnessIcon';
import { Button } from '@/components/ui/button';
import {
  isFavorite,
  useFavoriteModels,
  type FavoriteModel,
} from '@/lib/favorites';
import { harnessBrand, providerBrand, type Brand } from '@/lib/harnesses';
import {
  choiceLabel,
  effectiveModel,
  groupModels,
  isCustom,
  isDefaultOnly,
  keepOptions,
  modelName,
  modelOptionsFor,
  onValue,
  toggleLabels,
  type CatalogModel,
  type Choice,
  type ModelCatalog,
  type ModelOption,
} from '@/lib/models';
import { cn } from '@/lib/utils';
import type {
  DraftModelTarget,
  HarnessChoice,
  HarnessSwitch,
} from './ModelPicker';
import { InfoTip, Reasoning, Segmented } from './ModelPickerControls';

type Entry =
  | { kind: 'default' }
  | { kind: 'model'; id: string }
  /** A typed model id (harnesses that take any). */
  | { kind: 'custom'; id: string }
  /** A model of another harness ('' for its default). */
  | { kind: 'other'; harness: string; id: string };

const entryKey = (e: Entry) => {
  switch (e.kind) {
    case 'default':
      return 'default';
    case 'other':
      return `o:${e.harness}:${e.id}`;
    default:
      return `${e.kind}:${e.id}`;
  }
};

/** The model of an entry of the current harness. */
const entryModel = (e: Entry) =>
  e.kind === 'model' || e.kind === 'custom' ? e.id : '';

const isCurrentEntry = (e: Entry) =>
  e.kind === 'default' || e.kind === 'model' || e.kind === 'custom';

/** One line of the list. */
interface Row {
  entry: Entry;
  title: string;
  description?: string;
  tag?: string;
  detail?: string;
  icon: Brand;
  /** What starring the row keeps (models only). */
  star?: FavoriteModel;
}

/** Rows under one heading: a provider group, or a harness while searching. */
interface Section {
  key: string;
  label?: string;
  /** The heading's icon. */
  harness?: string;
  rows: Row[];
}

/** What the rail shows: the starred models or one harness's. */
type View = { kind: 'favorites' } | { kind: 'harness'; id: string };

const words = (q: string) => q.toLowerCase().split(/\s+/).filter(Boolean);

const modelIcon = (harness: string, m: { id: string; group?: string }) =>
  providerBrand(m.group, m.id) ?? harnessBrand(harness);

/** Touch-primary devices (phones, tablets): focusing search brings up the on-screen keyboard. */
export const isCoarsePointer = () =>
  globalThis.matchMedia?.('(pointer: coarse)').matches ?? false;

/**
 * The harness has no login it could start with (an account or team credential
 * that is not connected or broken): the picker leaves it out.
 */
function lacksLogin(h: HarnessChoice): boolean {
  const l = h.catalog?.login;
  return (
    (l?.source === 'account' || l?.source === 'team') &&
    (!l.connected || l.status === 'error')
  );
}

export function PickerPanel({
  catalog,
  value,
  pickedOptions,
  onChange,
  onClose,
  defaultLabel,
  allowCustom,
  side,
  label,
  current,
  harnessSwitch,
  multiSelect,
  selectedModels,
  onSelectedModelsChange,
  footerEnd,
  autoFocusSearch,
  onOpenLogins,
  onRefresh,
  canRefresh,
}: {
  catalog: ModelCatalog | undefined;
  value: Choice;
  pickedOptions: Choice['options'];
  onChange: (c: Choice) => void;
  onClose: () => void;
  defaultLabel: string;
  allowCustom: boolean;
  side: 'top' | 'bottom';
  label: string;
  current: { id: string; name: string; iconUrl?: string };
  harnessSwitch?: HarnessSwitch;
  multiSelect?: boolean;
  selectedModels?: DraftModelTarget[];
  onSelectedModelsChange?: (models: DraftModelTarget[]) => void;
  footerEnd?: ReactNode;
  autoFocusSearch: boolean;
  onOpenLogins?: () => void;
  onRefresh?: (harness: string) => Promise<unknown>;
  canRefresh?: (harness: string) => boolean;
}) {
  const id = useId();
  const listId = `${id}-list`;
  const { favorites, toggle: toggleFavorite } = useFavoriteModels();
  const [query, setQuery] = useState('');
  const [pending, setPending] = useState<{ harness: string; model: string }>();
  const [switchError, setSwitchError] = useState<string>();
  const [refreshing, setRefreshing] = useState(false);
  const [refreshError, setRefreshError] = useState<string>();
  const [activeKey, setActiveKey] = useState<string>();
  const input = useRef<HTMLInputElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);

  // The current harness first, then those the agent can switch to: those
  // without a login to start with stay out until one is connected.
  const rail: HarnessChoice[] = [
    { id: current.id, name: current.name, iconUrl: current.iconUrl, catalog },
    ...(harnessSwitch?.others ?? []).filter((h) => !lacksLogin(h)),
  ];
  const harnessOf = (h: string) => rail.find((x) => x.id === h);
  // The model in effect: the chosen one, or the harness's default.
  const selected = effectiveModel(catalog, value.model);
  const starred = favorites.filter((f) => {
    const h = harnessOf(f.harness);
    return h && h.installed !== false && !isDefaultOnly(h.catalog);
  });
  // Favorites first when there are any to pick from.
  const [view, setView] = useState<View>(() =>
    starred.length > 0
      ? { kind: 'favorites' }
      : { kind: 'harness', id: current.id },
  );
  const viewed =
    view.kind === 'harness' ? (harnessOf(view.id) ?? rail[0]) : undefined;

  const q = query.trim();
  const w = words(q);
  const matches = (s: string) => w.every((x) => s.toLowerCase().includes(x));

  const focusSearch = () => {
    if (autoFocusSearch) input.current?.focus();
  };

  // Back to the list, with the search box focused again for the keyboard.
  const cancelPending = () => {
    setPending(undefined);
    focusSearch();
  };

  const starOf = (h: string, m: CatalogModel): FavoriteModel => ({
    harness: h,
    model: m.id,
    name: m.name,
  });

  /** The rows of the current harness: all of them, or those matching. */
  const currentRows = (): Row[] => {
    const nameMatch = !!q && matches(current.name);
    const groups = groupModels(catalog, nameMatch ? '' : query, selected);
    const rows: Row[] = [];
    for (const g of groups) {
      for (const m of g.models) {
        rows.push({
          entry: { kind: 'model', id: m.id },
          title: m.name,
          description: m.description,
          tag: isCustom(catalog, m.id) ? 'custom' : undefined,
          icon: modelIcon(current.id, m),
          star: m.id ? starOf(current.id, m) : undefined,
        });
      }
    }
    const custom =
      allowCustom &&
      !!catalog?.customModels &&
      !!q &&
      !/\s/.test(q) &&
      !rows.some((r) => r.entry.kind === 'model' && r.entry.id === q);
    if (custom) {
      rows.push({
        entry: { kind: 'custom', id: q },
        title: `Use “${q}”`,
        description: 'A model id the harness does not list',
        icon: harnessBrand(current.id),
      });
    }
    return rows;
  };

  /** The rows of another harness: its models. */
  const otherRows = (h: HarnessChoice): Row[] => {
    // Nothing of a harness that is not installed is offered but installing it.
    if (h.installed === false) return [];
    const nameMatch = !!q && matches(h.name);
    const rows: Row[] = [];
    for (const g of groupModels(h.catalog, nameMatch ? '' : query, '')) {
      for (const m of g.models) {
        rows.push({
          entry: { kind: 'other', harness: h.id, id: m.id },
          title: m.name,
          description: m.description,
          icon: modelIcon(h.id, m),
          star: m.id ? starOf(h.id, m) : undefined,
        });
      }
    }
    return rows;
  };

  const favoriteRows = (): Row[] =>
    starred.map((f) => {
      const h = harnessOf(f.harness)!;
      const m: CatalogModel = h.catalog?.models.find(
        (x) => x.id === f.model,
      ) ?? { id: f.model, name: f.name };
      return {
        entry:
          h.id === current.id
            ? { kind: 'model', id: f.model }
            : { kind: 'other', harness: h.id, id: f.model },
        title: m.name,
        description: m.description,
        detail: h.name,
        icon: modelIcon(h.id, m),
        star: starOf(h.id, m),
      };
    });

  /** A harness's models under their provider headings (when there are several). */
  const groupedSections = (h: HarnessChoice): Section[] => {
    const isCurrent = h.id === current.id;
    const rows = isCurrent ? currentRows() : otherRows(h);
    const groups = groupModels(h.catalog, '', isCurrent ? selected : '');
    const named = groups.filter((g) => g.name);
    if (named.length < 2) return [{ key: `h:${h.id}`, rows }];
    const groupOf = (r: Row) => {
      const model = r.entry.kind === 'default' ? '' : r.entry.id;
      return groups.find((g) => g.models.some((m) => m.id === model))?.name;
    };
    const sections: Section[] = [];
    for (const r of rows) {
      const g = groupOf(r);
      const last = sections[sections.length - 1];
      if (last && last.label === g) last.rows.push(r);
      else sections.push({ key: `g:${h.id}:${g ?? ''}`, label: g, rows: [r] });
    }
    return sections;
  };

  let sections: Section[];
  if (q) {
    // A search goes through every harness, each under its own heading.
    sections = rail
      .map((h) => ({
        key: `h:${h.id}`,
        label: rail.length > 1 ? h.name : undefined,
        harness: h.id,
        rows: h.id === current.id ? currentRows() : otherRows(h),
      }))
      .filter((s) => s.rows.length > 0);
  } else if (view.kind === 'favorites') {
    sections = [{ key: 'favorites', rows: favoriteRows() }];
  } else {
    sections = groupedSections(viewed!);
  }
  const rows = sections.flatMap((s) => s.rows);

  const currentIndex = rows.findIndex(
    (r) => isCurrentEntry(r.entry) && entryModel(r.entry) === selected,
  );
  const found = activeKey
    ? rows.findIndex((r) => entryKey(r.entry) === activeKey)
    : -1;
  const index =
    rows.length === 0
      ? -1
      : found >= 0
        ? found
        : q
          ? 0
          : Math.max(0, currentIndex);
  const activeRow = index >= 0 ? rows[index] : undefined;
  const moveTo = (i: number) => setActiveKey(entryKey(rows[i].entry));

  const targetOfEntry = (e: Entry): DraftModelTarget => {
    if (e.kind === 'other') {
      const h = harnessOf(e.harness);
      const lbl =
        modelName(h?.catalog, e.id) || `${h?.name ?? e.harness} default`;
      return { harness: e.harness, model: e.id, options: {}, label: lbl };
    }
    const m = entryModel(e);
    const opts = keepOptions(catalog, m, pickedOptions);
    return {
      harness: current.id,
      model: m,
      options: opts,
      label: choiceLabel(catalog, { model: m, options: opts }, defaultLabel),
    };
  };

  const toggleMulti = (e: Entry) => {
    if (!onSelectedModelsChange) return;
    setPending(undefined);
    const target = targetOfEntry(e);
    const base: DraftModelTarget[] =
      selectedModels && selectedModels.length > 0
        ? selectedModels
        : [
            {
              harness: current.id,
              model: selected,
              options: value.options,
              label: choiceLabel(catalog, value, defaultLabel),
            },
          ];
    const exists = base.some(
      (x) => x.harness === target.harness && x.model === target.model,
    );
    const next = exists
      ? base.filter(
          (x) => !(x.harness === target.harness && x.model === target.model),
        )
      : [...base, target];
    if (next.length <= 1) {
      onSelectedModelsChange([]);
      if (next.length === 1 && next[0].harness === current.id) {
        onChange({ model: next[0].model, options: next[0].options });
      }
    } else {
      onSelectedModelsChange(next);
    }
  };

  const pick = (model: string) => {
    setPending(undefined);
    if (selectedModels?.length) onSelectedModelsChange?.([]);
    onChange({ model, options: keepOptions(catalog, model, pickedOptions) });
  };
  const activate = (e: Entry, shiftKey = false) => {
    const installed =
      e.kind !== 'other' || harnessOf(e.harness)?.installed !== false;
    if (multiSelect && shiftKey && onSelectedModelsChange && installed) {
      toggleMulti(e);
      return;
    }
    if (e.kind !== 'other') {
      pick(entryModel(e));
    } else if (installed && harnessSwitch && !harnessSwitch.busy) {
      setSwitchError(undefined);
      harnessSwitch.onSwitch(e.harness, e.id).then(
        () => finishSwitch(e.harness),
        (err) =>
          setSwitchError(
            err instanceof Error ? err.message : 'Could not use the harness',
          ),
      );
    } else {
      setPending({ harness: e.harness, model: e.id });
    }
  };
  const setOption = (o: ModelOption, v: string) => {
    if (v !== '') {
      onChange({ model: selected, options: { ...value.options, [o.id]: v } });
    }
  };
  const chooseView = (v: View) => {
    setView(v);
    setQuery('');
    setActiveKey(undefined);
    setRefreshError(undefined);
  };

  const refreshTarget =
    view.kind === 'harness'
      ? viewed && viewed.installed !== false
        ? viewed
        : undefined
      : rail[0];
  const canRefreshTarget =
    !!onRefresh &&
    !!refreshTarget &&
    refreshTarget.id !== '' &&
    (!canRefresh || canRefresh(refreshTarget.id));
  const refreshLabel = refreshTarget?.name
    ? `Refresh ${refreshTarget.name} models`
    : 'Refresh models';
  const handleRefresh = async () => {
    if (!onRefresh || !refreshTarget || refreshing) return;
    setRefreshing(true);
    setRefreshError(undefined);
    try {
      await onRefresh(refreshTarget.id);
    } catch (e) {
      setRefreshError(
        e instanceof Error ? e.message : 'Could not refresh models',
      );
    } finally {
      setRefreshing(false);
    }
  };

  const finishSwitch = (harness: string) => {
    setPending(undefined);
    chooseView({ kind: 'harness', id: harness });
    focusSearch();
  };

  const optionId = (i: number) => `${id}-opt-${i}`;
  useEffect(() => {
    document
      .getElementById(optionId(index))
      ?.scrollIntoView?.({ block: 'nearest' });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [index, view]);

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    const n = rows.length;
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault();
        if (n) moveTo((index + 1) % n);
        break;
      case 'ArrowUp':
        e.preventDefault();
        if (n) moveTo((index - 1 + n) % n);
        break;
      case 'Home':
        if (!q && n) {
          e.preventDefault();
          moveTo(0);
        }
        break;
      case 'End':
        if (!q && n) {
          e.preventDefault();
          moveTo(n - 1);
        }
        break;
      case 'Enter':
        e.preventDefault();
        if (activeRow) activate(activeRow.entry, e.shiftKey);
        break;
    }
  };

  const renderRow = (r: Row) => {
    const key = entryKey(r.entry);
    const i = rows.indexOf(r);
    const model = isCurrentEntry(r.entry) ? entryModel(r.entry) : undefined;
    const isMultiSelected =
      !!multiSelect &&
      !!selectedModels &&
      selectedModels.length > 1 &&
      selectedModels.some((x) =>
        r.entry.kind === 'other'
          ? x.harness === r.entry.harness && x.model === r.entry.id
          : x.harness === current.id && x.model === model,
      );
    const isCurrent =
      !(multiSelect && selectedModels && selectedModels.length > 1) &&
      model !== undefined &&
      model === selected;
    const chosenForSwitch =
      r.entry.kind === 'other' &&
      pending?.harness === r.entry.harness &&
      pending.model === r.entry.id;
    const starredRow =
      !!r.star && isFavorite(favorites, r.star.harness, r.star.model);
    return (
      <li
        key={key}
        id={optionId(i)}
        role="option"
        aria-selected={i === index}
        aria-label={r.title}
        aria-description={r.description}
        data-current={isCurrent || isMultiSelected || undefined}
        data-multi-selected={isMultiSelected || undefined}
        data-pending={chosenForSwitch || undefined}
        title={r.entry.kind === 'default' ? undefined : r.entry.id || undefined}
        onMouseMove={() => i !== index && setActiveKey(key)}
        onMouseDown={(ev) => ev.preventDefault()}
        onClick={(ev) => activate(r.entry, ev.shiftKey)}
        className={cn(
          'group flex h-7 cursor-pointer items-center gap-2 rounded-md px-2 text-sm',
          i === index && 'bg-accent',
        )}
      >
        <BrandIcon brand={r.icon} />
        <span className="min-w-0 truncate">{r.title}</span>
        {(isCurrent || isMultiSelected || chosenForSwitch) && (
          <Check
            className={cn(
              'size-4 shrink-0',
              (chosenForSwitch || isMultiSelected) && 'text-info',
            )}
            aria-hidden
          />
        )}
        <span className="flex-1" />
        {r.detail && (
          <span className="shrink-0 truncate text-xs text-muted-foreground">
            {r.detail}
          </span>
        )}
        {r.tag && (
          <span className="shrink-0 rounded-sm bg-muted px-1 text-2xs text-muted-foreground uppercase">
            {r.tag}
          </span>
        )}
        {r.description && (
          <InfoTip
            text={r.description}
            label={r.title}
            className={cn(
              'opacity-0 group-hover:opacity-100 pointer-coarse:opacity-100',
              i === index && 'opacity-100',
            )}
          />
        )}
        {r.star && (
          <button
            type="button"
            // The active row's star is the one Tab reaches from the search.
            tabIndex={i === index ? 0 : -1}
            aria-label={
              starredRow
                ? `Remove ${r.title} from favorites`
                : `Add ${r.title} to favorites`
            }
            aria-pressed={starredRow}
            onMouseDown={(ev) => ev.preventDefault()}
            onClick={(ev) => {
              ev.stopPropagation();
              toggleFavorite(r.star!);
              // The row leaves the favorites: keep the keyboard in the picker.
              if (starredRow && view.kind === 'favorites' && !q) {
                focusSearch();
              }
            }}
            className={cn(
              '-mr-1 shrink-0 rounded-md p-0.5 text-muted-foreground opacity-0 group-hover:opacity-100 hover:text-foreground focus-visible:opacity-100 focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none pointer-coarse:opacity-100',
              i === index && 'opacity-100',
              starredRow && 'text-warning opacity-100 hover:text-warning',
            )}
          >
            <Star
              className={cn('size-3.5', starredRow && 'fill-current')}
              aria-hidden
            />
          </button>
        )}
      </li>
    );
  };

  const isThreadScope = harnessSwitch?.scope === 'thread';
  // What the list says before the rows of another harness.
  const needsInstall = viewed?.installed === false && !!harnessSwitch;
  const intro = !q &&
    !needsInstall &&
    viewed &&
    viewed.id !== current.id &&
    harnessSwitch && (
      <li
        role="presentation"
        className="grid gap-1 px-2.5 pt-1.5 pb-2 text-xs text-muted-foreground"
      >
        <span>
          {isThreadScope
            ? `A model here moves this thread to ${viewed.name}.`
            : `A model here starts the new thread on ${viewed.name}.`}
        </span>
        {switchError && (
          <span role="alert" className="text-destructive">
            {switchError}
          </span>
        )}
      </li>
    );

  // The list takes the room the page has above (or below) the trigger, and
  // the popover moves left when it would reach past the right edge.
  const [box, setBox] = useState({ height: 236, shift: 0 });
  useLayoutEffect(() => {
    const p = panel.current;
    const b = body.current;
    const host = p?.parentElement;
    if (!p || !b || !host) return;
    const r = host.getBoundingClientRect();
    const room =
      side === 'top' ? r.top - 64 : window.innerHeight - r.bottom - 16;
    const chrome = p.offsetHeight - b.offsetHeight;
    const height = Math.min(236, Math.max(160, room - chrome - 8));
    const vw = document.documentElement.clientWidth || window.innerWidth;
    const shift = Math.max(
      Math.min(0, vw - 16 - (r.left + p.offsetWidth)),
      16 - r.left,
    );
    setBox((x) =>
      x.height === height && x.shift === shift ? x : { height, shift },
    );
  }, [side, pending, selected]);

  const shown = modelOptionsFor(catalog, selected);
  const toggles = shown?.options.filter((o) => o.kind === 'toggle') ?? [];
  const pendingTarget = pending && harnessOf(pending.harness);
  const tabs: { view: View; key: string }[] = [
    { view: { kind: 'favorites' }, key: 'favorites' },
    ...rail.map((h) => ({
      view: { kind: 'harness', id: h.id } as View,
      key: `h:${h.id}`,
    })),
  ];
  const viewKey =
    view.kind === 'favorites' ? 'favorites' : `h:${viewed?.id ?? ''}`;
  const onRailKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const i = tabs.findIndex((t) => t.key === viewKey);
    let next: number;
    if (e.key === 'ArrowDown') next = (i + 1) % tabs.length;
    else if (e.key === 'ArrowUp') next = (i - 1 + tabs.length) % tabs.length;
    else if (e.key === 'Home') next = 0;
    else if (e.key === 'End') next = tabs.length - 1;
    else return;
    e.preventDefault();
    chooseView(tabs[next].view);
    e.currentTarget
      .querySelector<HTMLButtonElement>(`[data-tab="${tabs[next].key}"]`)
      ?.focus();
  };

  return (
    <div
      ref={panel}
      role="dialog"
      aria-label={`Choose ${label.toLowerCase()}`}
      onKeyDown={(e) => {
        if (e.key !== 'Escape') return;
        e.preventDefault();
        e.stopPropagation();
        // The question about switching goes first.
        if (pending) cancelPending();
        else onClose();
      }}
      style={
        {
          left: box.shift,
          '--picker-body': `${box.height}px`,
        } as CSSProperties
      }
      className={cn(
        'absolute z-40 flex w-[min(32rem,calc(100vw-2rem))] flex-col material rounded-xl border border-border text-sm text-popover-foreground',
        side === 'top' ? 'bottom-full mb-2' : 'top-full mt-1',
      )}
    >
      <div className="flex min-h-0 flex-col sm:flex-row">
        <div
          ref={body}
          className="flex min-w-0 flex-1"
          style={{ height: box.height }}
        >
          <div className="flex w-9 shrink-0 flex-col border-r py-0.5">
            <div
              role="tablist"
              aria-label="Model lists"
              aria-orientation="vertical"
              onKeyDown={onRailKey}
              className="flex min-h-0 flex-1 flex-col overflow-y-auto"
            >
              <RailTab
                tabKey="favorites"
                label="Favorites"
                selected={viewKey === 'favorites'}
                controls={listId}
                onSelect={() => chooseView({ kind: 'favorites' })}
              >
                <Star
                  className={cn(
                    'size-4',
                    starred.length > 0 && 'fill-current text-warning',
                  )}
                  aria-hidden
                />
              </RailTab>
              <div aria-hidden className="mx-auto my-1 h-px w-6 bg-border" />
              {rail.map((h) => (
                <RailTab
                  key={h.id}
                  tabKey={`h:${h.id}`}
                  label={h.name || 'Models'}
                  selected={viewKey === `h:${h.id}`}
                  controls={listId}
                  onSelect={() => chooseView({ kind: 'harness', id: h.id })}
                >
                  <HarnessIcon harness={h.id} iconUrl={h.iconUrl} />
                </RailTab>
              ))}
            </div>
            {onOpenLogins && (
              <button
                type="button"
                aria-label="Provider logins"
                title="Provider logins"
                onMouseDown={(e) => e.preventDefault()}
                onClick={onOpenLogins}
                className="group flex h-8 w-full shrink-0 items-center justify-center text-muted-foreground hover:text-foreground focus-visible:outline-none"
              >
                <span className="flex size-7 items-center justify-center rounded-md group-hover:bg-accent group-focus-visible:ring-1 group-focus-visible:ring-ring">
                  <Settings className="size-4" aria-hidden />
                </span>
              </button>
            )}
          </div>
          <div className="flex min-w-0 flex-1 flex-col">
            <div className="relative flex shrink-0 items-center gap-2 border-b px-2.5 after:absolute after:inset-x-0 after:-bottom-px after:h-px after:origin-left after:scale-x-0 after:bg-primary after:transition-transform focus-within:after:scale-x-100 motion-reduce:after:transition-none">
              <Search
                className="size-3.5 shrink-0 text-muted-foreground"
                aria-hidden
              />
              <input
                ref={input}
                autoFocus={autoFocusSearch}
                role="combobox"
                aria-label="Search models"
                aria-expanded="true"
                aria-controls={listId}
                aria-activedescendant={index >= 0 ? optionId(index) : undefined}
                aria-autocomplete="list"
                value={query}
                onChange={(e) => {
                  setQuery(e.target.value);
                  setActiveKey(undefined);
                }}
                onKeyDown={onKeyDown}
                placeholder={
                  allowCustom && catalog?.customModels
                    ? 'Search or type provider/model…'
                    : 'Search models…'
                }
                className="h-8 w-full bg-transparent text-base placeholder:text-muted-foreground focus:outline-none md:text-sm"
              />
              {canRefreshTarget && (
                <button
                  type="button"
                  aria-label={refreshLabel}
                  title={refreshLabel}
                  disabled={refreshing}
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => void handleRefresh()}
                  className="-mr-1 flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:pointer-events-none disabled:opacity-60"
                >
                  <RefreshCw
                    className={cn('size-3.5', refreshing && 'animate-spin')}
                    aria-hidden
                  />
                </button>
              )}
            </div>
            {refreshError && (
              <p
                role="alert"
                className="shrink-0 border-b px-2.5 py-1 text-xs text-destructive"
              >
                {refreshError}
              </p>
            )}
            <ul
              id={listId}
              role="listbox"
              aria-label="Models"
              className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-0.5"
            >
              {intro}
              {sections.map((s) => (
                <li key={s.key} role="presentation">
                  <ul role="group" aria-label={s.label ?? 'Models'}>
                    {s.label && (
                      <li
                        role="presentation"
                        className="flex items-center gap-1.5 px-2 pt-2 pb-0.5 text-2xs font-medium text-subtle-foreground"
                      >
                        {s.harness && (
                          <HarnessIcon
                            harness={s.harness}
                            iconUrl={harnessOf(s.harness)?.iconUrl}
                            className="size-3"
                          />
                        )}
                        {s.label}
                        {q && s.harness !== current.id && harnessSwitch && (
                          <span className="tracking-normal normal-case">
                            {harnessOf(s.harness ?? '')?.installed === false
                              ? '· needs install'
                              : isThreadScope
                                ? '· moves this thread'
                                : '· for the new thread'}
                          </span>
                        )}
                      </li>
                    )}
                    {s.rows.map(renderRow)}
                  </ul>
                </li>
              ))}
              {rows.length === 0 && (
                <li
                  role="presentation"
                  className="px-2.5 py-3 text-muted-foreground"
                >
                  {needsInstall && !q
                    ? `${viewed?.name} is not installed.`
                    : q
                      ? 'No model matches.'
                      : view.kind === 'favorites'
                        ? 'No favorites yet: star a model to keep it here.'
                        : 'No models.'}
                </li>
              )}
            </ul>
          </div>
        </div>
        <aside className="border-t sm:max-h-[var(--picker-body)] sm:w-40 sm:shrink-0 sm:overflow-y-auto sm:border-t-0 sm:border-l">
          {needsInstall && !q && viewed && harnessSwitch ? (
            <InstallPanel key={viewed.id} sw={harnessSwitch} target={viewed} />
          ) : pending && harnessSwitch ? (
            <SwitchConfirm
              key={`${pending.harness}:${pending.model}`}
              sw={harnessSwitch}
              target={pendingTarget}
              model={pending.model}
              onCancel={cancelPending}
              onDone={() => finishSwitch(pending.harness)}
            />
          ) : (
            <Reasoning
              model={selected}
              modelLabel={selected ? modelName(catalog, selected) : ''}
              shown={shown}
              value={value}
              onSet={setOption}
            />
          )}
        </aside>
      </div>
      {(toggles.length > 0 || multiSelect || footerEnd) && (
        <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5 border-t px-2.5 py-1">
          {toggles.length > 0 && (
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
              {toggles.map((o) => {
                const [off, on] = toggleLabels(o);
                return (
                  <Segmented
                    key={o.id}
                    label={off === 'Standard' ? 'Speed' : o.name}
                    ariaLabel={o.name}
                    hint={o.description}
                    values={[
                      { value: o.values[0].value, name: off },
                      { value: onValue(o), name: on },
                    ]}
                    // Nothing chosen is the harness's default: off.
                    selected={value.options[o.id] ?? o.values[0].value}
                    onSelect={(v) => setOption(o, v)}
                  />
                );
              })}
            </div>
          )}
          {multiSelect && (
            <div className="flex items-center gap-2 text-xs text-muted-foreground">
              {selectedModels && selectedModels.length > 1 ? (
                <>
                  <span className="font-medium text-foreground">
                    {selectedModels.length} models selected (parallel threads)
                  </span>
                  <button
                    type="button"
                    onClick={() => onSelectedModelsChange?.([])}
                    className="rounded px-1.5 py-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                  >
                    Clear
                  </button>
                </>
              ) : (
                <span>Shift-click to select multiple models</span>
              )}
            </div>
          )}
          {footerEnd && <div className="ml-auto">{footerEnd}</div>}
        </div>
      )}
    </div>
  );
}

function RailTab({
  tabKey,
  label,
  selected,
  controls,
  onSelect,
  children,
}: {
  tabKey: string;
  label: string;
  selected: boolean;
  controls: string;
  onSelect: () => void;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      role="tab"
      data-tab={tabKey}
      aria-label={label}
      aria-selected={selected}
      aria-controls={controls}
      tabIndex={selected ? 0 : -1}
      title={label}
      onMouseDown={(e) => e.preventDefault()}
      onClick={onSelect}
      className={cn(
        'group relative flex h-8 w-full shrink-0 items-center justify-center text-muted-foreground hover:text-foreground focus-visible:outline-none',
        selected &&
          'text-foreground after:absolute after:inset-y-2 after:right-0 after:w-0.5 after:rounded-l-full after:bg-primary',
      )}
    >
      <span
        className={cn(
          'relative flex size-7 items-center justify-center rounded-md group-hover:bg-accent group-focus-visible:ring-1 group-focus-visible:ring-ring',
          selected && 'bg-accent',
        )}
      >
        {children}
      </span>
    </button>
  );
}

/** Where a harness that is not installed on the agent has its models: one button. */
function InstallPanel({
  sw,
  target,
}: {
  sw: HarnessSwitch;
  target: HarnessChoice;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const cannot = !sw.onInstall;
  const install = async () => {
    setBusy(true);
    setError(undefined);
    try {
      await sw.onInstall?.(target.id);
    } catch (e) {
      setError(
        e instanceof Error ? e.message : 'Could not install the harness',
      );
    }
    setBusy(false);
  };
  return (
    <div
      role="group"
      aria-label={`Install ${target.name}`}
      className="flex h-full flex-col justify-center gap-2 p-3"
    >
      <Button
        size="lg"
        className="w-full"
        disabled={busy || cannot}
        onClick={install}
      >
        {busy ? (
          <Loader2 className="animate-spin" aria-hidden />
        ) : (
          <Download aria-hidden />
        )}
        Install {target.name}
      </Button>
      <p className="text-center text-xs text-muted-foreground">
        {cannot
          ? `Only ${sw.agentName}'s owner can install harnesses.`
          : `Adds ${target.name} to ${sw.agentName}; its models show here once installed. Other threads keep their harness.`}
      </p>
      {error && (
        <p role="alert" className="text-center text-xs text-destructive">
          {error}
        </p>
      )}
    </div>
  );
}

/**
 * What stands in the way of using a harness, in place of the reasoning
 * column: it is not installed on the agent yet (install and use it), or this
 * thread is running and cannot move now.
 */
function SwitchConfirm({
  sw,
  target,
  model,
  onCancel,
  onDone,
}: {
  sw: HarnessSwitch;
  target: HarnessChoice | undefined;
  model: string;
  onCancel: () => void;
  onDone: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  if (!target) return null;
  const needsInstall = target.installed === false;
  const modelLabel = model
    ? modelName(target.catalog, model)
    : `${target.name}'s default model`;
  const what = sw.scope === 'thread' ? 'this thread' : 'the new thread';
  const go = async () => {
    setBusy(true);
    setError(undefined);
    try {
      if (needsInstall) await sw.onInstall?.(target.id);
      await sw.onSwitch(target.id, model);
      onDone();
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not use the harness');
      setBusy(false);
    }
  };
  const cannotInstall = needsInstall && !sw.onInstall;
  return (
    <div
      role="group"
      aria-label={
        needsInstall ? `Install ${target.name}` : `Use ${target.name}`
      }
      className="grid gap-2 p-3"
    >
      <p className="flex items-center gap-2 font-medium">
        <HarnessIcon harness={target.id} iconUrl={target.iconUrl} />
        <span>
          {needsInstall
            ? `Install ${target.name} on ${sw.agentName}`
            : `Use ${target.name} for ${what}`}
        </span>
      </p>
      <p className="text-xs text-muted-foreground">
        {needsInstall
          ? `${sw.agentName}'s other threads keep their harness. `
          : ''}
        Model: {modelLabel}.
        {sw.scope === 'thread' &&
          ` ${target.name} starts on the next message, carrying your conversation forward via automatic context handoff.`}
      </p>
      {cannotInstall && (
        <p role="alert" className="text-xs text-warning">
          Only {sw.agentName}'s owner can install harnesses.
        </p>
      )}
      {sw.busy && (
        <p role="alert" className="text-xs text-warning">
          This thread is still running. Change its harness once it has finished
          (or stop it).
        </p>
      )}
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button
          size="sm"
          disabled={busy || sw.busy || cannotInstall}
          onClick={go}
        >
          {busy && <Loader2 className="animate-spin" aria-hidden />}
          {needsInstall ? 'Install and use' : `Use ${target.name}`}
        </Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}
