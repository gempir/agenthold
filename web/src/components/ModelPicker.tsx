import { useEffect, useRef, useState, type ReactNode } from 'react';
import { ChevronDown } from 'lucide-react';
import { HarnessIcon } from '@/components/HarnessIcon';
import { harnessLabel } from '@/lib/harnesses';
import {
  choiceLabel,
  choiceParts,
  type Choice,
  type ModelCatalog,
} from '@/lib/models';
import { cn } from '@/lib/utils';
import { PickerPanel, isCoarsePointer } from './ModelPickerPanel';

/** A harness a thread can use, with what is known of its models. */
export interface HarnessChoice {
  id: string;
  name: string;
  iconUrl?: string;
  /** Installed on the agent (default). Others must be installed before use. */
  installed?: boolean;
  /** Its catalog: what it reported, or the built-in list; undefined while unknown. */
  catalog?: ModelCatalog;
}

/** A model target chosen for parallel multi-model thread launch on a draft. */
export interface DraftModelTarget {
  harness: string;
  model: string;
  options: Record<string, string>;
  label: string;
}

/**
 * Lets the picker use another harness: the other harnesses get their own
 * place in the rail, and picking one of their models uses it at once for this
 * thread (or the thread being drafted). A harness the agent has not installed
 * asks to install it first.
 */
export interface HarnessSwitch {
  agentName: string;
  others: HarnessChoice[];
  /** 'thread' moves a running thread (with context handoff); 'draft' chooses for a thread not started yet. */
  scope?: 'thread' | 'draft';
  /** Uses the harness (rejects with the reason it could not). */
  onSwitch: (harness: string, model: string) => Promise<unknown>;
  /** Installs a harness on the agent; absent when the user cannot. */
  onInstall?: (harness: string) => Promise<unknown>;
  /** The thread is running: it cannot change harness now. */
  busy?: boolean;
}

/**
 * The model picker: a compact trigger (the harness's logo, "Opus 5.5 Medium")
 * that opens a popover in three columns. A rail on the left holds the starred
 * models and one entry per harness; the middle lists the models of the one
 * chosen there, under a search box that searches every harness; the right
 * column sets the reasoning effort of the current model. Toggles such as
 * fast mode sit in the footer. Choices apply at once and the popover stays
 * open, so a model and its reasoning are set in one go. In the list, arrows
 * move, Enter picks and Escape closes; the star of a row keeps it in
 * Favorites (in this browser).
 *
 * With harnessSwitch the other harnesses join the rail; picking one of their
 * models asks to switch the agent (all its threads) to that harness.
 */
export function ModelPicker({
  catalog,
  value,
  onChange,
  defaultLabel,
  defaultChoice,
  disabled,
  allowCustom = true,
  side = 'top',
  label = 'Model',
  harness,
  harnessSwitch,
  multiSelect = false,
  selectedModels = [],
  onSelectedModelsChange,
  footerEnd,
  onOpenLogins,
  onRefresh,
  canRefresh,
  className,
}: {
  catalog: ModelCatalog | undefined;
  value: Choice;
  onChange: (c: Choice) => void;
  /** The entry for model '' ("Agent default", "Harness default"). */
  defaultLabel: string;
  defaultChoice?: Choice;
  disabled?: boolean;
  /** Offer typed model ids (harnesses that take them); owners only. */
  allowCustom?: boolean;
  side?: 'top' | 'bottom';
  /** Accessible name of the trigger. */
  label?: string;
  /** The harness the catalog is of (its id is also in the catalog). */
  harness?: { id: string; name: string; iconUrl?: string };
  harnessSwitch?: HarnessSwitch;
  /** Allow Shift+clicking multiple models to launch parallel threads (drafts only). */
  multiSelect?: boolean;
  selectedModels?: DraftModelTarget[];
  onSelectedModelsChange?: (models: DraftModelTarget[]) => void;
  /** Shown at the bottom right of the popover (e.g. the permission mode). */
  footerEnd?: ReactNode;
  /** Opens the provider login settings (a gear below the rail). */
  onOpenLogins?: () => void;
  /** Re-fetches the model catalog from the harness (bypassing cached models). */
  onRefresh?: (harness: string) => Promise<unknown>;
  /** Restricts which harnesses can be refreshed (default: any installed harness). */
  canRefresh?: (harness: string) => boolean;
  className?: string;
}) {
  const [open, setOpen] = useState(false);
  const [autoFocusSearch, setAutoFocusSearch] = useState(true);
  const nextTouch = useRef(false);
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (!root.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener('mousedown', onDown);
    return () => document.removeEventListener('mousedown', onDown);
  }, [open]);

  const close = () => {
    setOpen(false);
    trigger.current?.focus();
  };

  const current = {
    id: harness?.id ?? catalog?.harness ?? '',
    name: harness?.name ?? harnessLabel(harness?.id ?? catalog?.harness ?? ''),
    iconUrl: harness?.iconUrl,
  };
  const displayValue =
    !value.model && Object.keys(value.options).length === 0 && defaultChoice
      ? defaultChoice
      : value;
  const [name, ...rest] = choiceParts(catalog, displayValue, defaultLabel);
  const isMulti = multiSelect && selectedModels.length > 1;
  const accessibleChoice = isMulti
    ? `${selectedModels.length} models (${selectedModels.map((m) => m.label).join(', ')})`
    : choiceLabel(catalog, displayValue, defaultLabel);
  return (
    <div ref={root} className={cn('relative min-w-0', className)}>
      <button
        ref={trigger}
        type="button"
        data-model-picker-trigger="true"
        aria-label={`${label}: ${accessibleChoice}`}
        aria-haspopup="dialog"
        aria-expanded={open}
        disabled={disabled}
        title={current.name || undefined}
        onPointerDown={(e) => {
          nextTouch.current = e.pointerType === 'touch';
        }}
        onClick={(e) => {
          const byTouch = e.detail > 0 && nextTouch.current;
          nextTouch.current = false;
          setAutoFocusSearch(!byTouch && !isCoarsePointer());
          setOpen((o) => !o);
        }}
        className="flex max-w-full min-w-0 items-center gap-1.5 rounded-full bg-hover px-2.5 py-1 text-left hover:bg-selected hover:text-foreground disabled:pointer-events-none disabled:opacity-60"
      >
        <HarnessIcon
          harness={current.id}
          iconUrl={current.iconUrl}
          className="size-3.5"
        />
        {isMulti ? (
          <span className="flex min-w-0 items-center gap-1 truncate">
            <span className="truncate">{selectedModels[0].label}</span>
            <span className="shrink-0 rounded-full bg-primary/15 px-1.5 py-0.5 text-2xs font-medium text-primary">
              +{selectedModels.length - 1}
            </span>
          </span>
        ) : (
          <span className="truncate">
            {name}
            {rest.length > 0 && (
              <>
                {' '}
                <span className="text-muted-foreground">
                  {rest.join(' · ')}
                </span>
              </>
            )}
          </span>
        )}
        <ChevronDown className="size-3 shrink-0 opacity-70" aria-hidden />
      </button>
      {open && (
        <PickerPanel
          catalog={catalog}
          value={displayValue}
          pickedOptions={value.options}
          onChange={onChange}
          onClose={close}
          defaultLabel={defaultLabel}
          allowCustom={allowCustom}
          side={side}
          label={label}
          current={current}
          harnessSwitch={harnessSwitch}
          multiSelect={multiSelect}
          selectedModels={selectedModels}
          onSelectedModelsChange={onSelectedModelsChange}
          footerEnd={footerEnd}
          autoFocusSearch={autoFocusSearch}
          onOpenLogins={
            onOpenLogins &&
            (() => {
              setOpen(false);
              onOpenLogins();
            })
          }
          onRefresh={onRefresh}
          canRefresh={canRefresh}
        />
      )}
    </div>
  );
}
