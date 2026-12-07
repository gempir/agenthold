import { useId, useRef, useState, type KeyboardEvent } from 'react';
import { Check, Info } from 'lucide-react';
import {
  modelOptionsFor,
  valueLabel,
  type Choice,
  type ModelOption,
} from '@/lib/models';
import { cn } from '@/lib/utils';

/** The reasoning effort levels of the current model. */
export function Reasoning({
  model,
  modelLabel,
  shown,
  value,
  onSet,
}: {
  model: string;
  modelLabel: string;
  shown: ReturnType<typeof modelOptionsFor>;
  value: Choice;
  onSet: (o: ModelOption, v: string) => void;
}) {
  const efforts = shown?.options.filter((o) => o.kind === 'effort') ?? [];
  const toggles = shown?.options.filter((o) => o.kind === 'toggle') ?? [];
  const hint = (text: string) => (
    <p className="px-1.5 text-xs text-muted-foreground">{text}</p>
  );
  return (
    <div className="grid grid-cols-[minmax(0,1fr)] gap-1 p-1.5">
      <div className="flex items-baseline justify-between gap-2 px-1.5 pt-0.5">
        <p className="text-2xs font-medium text-subtle-foreground">Reasoning</p>
        <span className="min-w-0 truncate text-xs text-muted-foreground">
          {modelLabel}
        </span>
      </div>
      {!model
        ? hint(
            'Uses the default model and its settings. Pick a model to set its reasoning.',
          )
        : !shown
          ? hint(
              'The reasoning options of this model show here once the agent has run.',
            )
          : efforts.length === 0
            ? hint(
                toggles.length > 0
                  ? 'This model has no effort levels.'
                  : 'This model has no reasoning options.',
              )
            : efforts.map((o) => {
                const current = [value.options[o.id], o.defaultValue].find(
                  (option) => o.values.some((v) => v.value === option),
                );
                const values = o.values.map((v) => ({
                  value: v.value,
                  name: valueLabel(o, v),
                  description: v.description,
                }));
                if (current === undefined) {
                  values.unshift({
                    value: '',
                    name: 'Default',
                    description: 'Uses the harness setting.',
                  });
                }
                return (
                  <Levels
                    key={o.id}
                    label={efforts.length > 1 ? o.name : undefined}
                    ariaLabel={efforts.length > 1 ? o.name : 'Effort'}
                    hint={o.description}
                    values={values}
                    selected={current ?? ''}
                    onSelect={(v) => onSet(o, v)}
                  />
                );
              })}
      {shown?.provisional &&
        efforts.length > 0 &&
        hint(
          'Levels as the harness reports them for its other models; it confirms them once the agent has used this model.',
        )}
    </div>
  );
}

interface Value {
  value: string;
  name: string;
  description?: string;
}

/**
 * Arrow keys for a radio group: move to the next or previous choice and
 * choose it, as native radios do.
 */
function radioKeys(values: Value[], onSelect: (v: string) => void) {
  return (e: KeyboardEvent<HTMLDivElement>) => {
    const radios = [
      ...e.currentTarget.querySelectorAll<HTMLButtonElement>('[role=radio]'),
    ];
    const i = radios.indexOf(e.target as HTMLButtonElement);
    if (i < 0) return;
    let next: number;
    if (e.key === 'ArrowDown' || e.key === 'ArrowRight')
      next = (i + 1) % radios.length;
    else if (e.key === 'ArrowUp' || e.key === 'ArrowLeft')
      next = (i - 1 + radios.length) % radios.length;
    else return;
    e.preventDefault();
    radios[next].focus();
    onSelect(values[next].value);
  };
}

/** Effort levels: a column of rows (a row of chips on a phone). */
function Levels({
  label,
  ariaLabel,
  hint,
  values,
  selected,
  onSelect,
}: {
  label?: string;
  ariaLabel: string;
  hint?: string;
  values: Value[];
  selected: string | undefined;
  onSelect: (v: string) => void;
}) {
  const cur = values.findIndex((v) => v.value === selected);
  return (
    <div className="grid gap-1">
      {label && (
        <span className="text-xs text-muted-foreground" title={hint}>
          {label}
        </span>
      )}
      <div
        role="radiogroup"
        aria-label={ariaLabel}
        title={label ? undefined : hint}
        onKeyDown={radioKeys(values, onSelect)}
        className="flex flex-wrap gap-1 sm:flex-col sm:gap-0.5"
      >
        {values.map((v, i) => {
          const on = i === cur;
          return (
            <button
              key={v.value}
              type="button"
              role="radio"
              aria-checked={on}
              tabIndex={(cur < 0 ? i === 0 : on) ? 0 : -1}
              title={v.description}
              onClick={() => onSelect(v.value)}
              className={cn(
                'flex h-7 items-center gap-2 rounded-md border px-2 text-sm hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none sm:w-full sm:justify-between sm:border-transparent',
                on && 'border-foreground/30 bg-accent font-medium',
              )}
            >
              <span className="truncate">{v.name}</span>
              <Check
                className={cn(
                  'size-3.5 shrink-0',
                  !on && 'hidden sm:invisible sm:block',
                )}
                aria-hidden
              />
            </button>
          );
        })}
      </div>
    </div>
  );
}

/** A two-way switch in the footer (fast mode: Standard or Fast). */
export function Segmented({
  label,
  ariaLabel,
  hint,
  values,
  selected,
  onSelect,
}: {
  label: string;
  ariaLabel?: string;
  hint?: string;
  values: Value[];
  selected: string | undefined;
  onSelect: (v: string) => void;
}) {
  const cur = values.findIndex((v) => v.value === selected);
  return (
    <div className="flex items-center gap-2">
      <span className="text-xs text-muted-foreground" title={hint}>
        {label}
      </span>
      <div
        role="radiogroup"
        aria-label={ariaLabel ?? label}
        onKeyDown={radioKeys(values, onSelect)}
        className="flex rounded-md border p-0.5"
      >
        {values.map((v, i) => (
          <button
            key={v.value}
            type="button"
            role="radio"
            aria-checked={i === cur}
            tabIndex={(cur < 0 ? i === 0 : i === cur) ? 0 : -1}
            title={v.description}
            onClick={() => onSelect(v.value)}
            className={cn(
              'h-6 rounded-sm px-2 text-xs text-muted-foreground hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none',
              i === cur && 'bg-accent font-medium text-foreground',
            )}
          >
            {v.name}
          </button>
        ))}
      </div>
    </div>
  );
}

const TIP_WIDTH = 256;

/**
 * An info icon with the description in a small popover beside it. Fixed
 * positioning keeps it from being clipped by the scrolling list; the option
 * itself carries the description for screen readers.
 */
export function InfoTip({
  text,
  label,
  className,
}: {
  text: string;
  label: string;
  className?: string;
}) {
  const tipId = useId();
  const btn = useRef<HTMLButtonElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);
  const show = () => {
    const r = btn.current?.getBoundingClientRect();
    if (!r) return;
    const fitsRight = r.right + 8 + TIP_WIDTH <= window.innerWidth;
    setPos({
      left: fitsRight ? r.right + 8 : Math.max(8, r.left - 8 - TIP_WIDTH),
      top: Math.max(8, r.top - 4),
    });
  };
  const hide = () => setPos(null);
  return (
    <>
      <button
        ref={btn}
        type="button"
        tabIndex={-1}
        aria-label={`About ${label}`}
        aria-describedby={pos ? tipId : undefined}
        onMouseEnter={show}
        onMouseLeave={hide}
        onMouseDown={(e) => e.preventDefault()}
        onClick={(e) => {
          e.stopPropagation();
          if (pos) hide();
          else show();
        }}
        className={cn(
          'shrink-0 rounded-full p-0.5 text-muted-foreground hover:text-foreground',
          className,
        )}
      >
        <Info className="size-3.5" aria-hidden />
      </button>
      {pos && (
        <span
          id={tipId}
          role="tooltip"
          style={{
            position: 'fixed',
            left: pos.left,
            top: pos.top,
            width: TIP_WIDTH,
          }}
          className="z-50 material rounded-xl border border-border p-2 text-xs leading-snug text-popover-foreground "
        >
          {text}
        </span>
      )}
    </>
  );
}
