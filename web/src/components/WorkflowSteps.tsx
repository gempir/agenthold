import { useRef } from 'react';
import { ArrowUp, ArrowDown, Plus, Trash2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Select } from '@/components/ui/select';

const reference = /\{\{steps\.(\d+)\.output\}\}/g;

// Keep references attached to the original step when positions change.
// A move cannot put a dependency after its consumer.
function rearrange(steps: string[], from: number, to: number | null) {
  const order = steps.map((_, i) => i);
  order.splice(from, 1);
  if (to !== null) order.splice(to, 0, from);

  return order.map((old) =>
    steps[old]!.replace(reference, (_, number: string) => {
      const source = order.indexOf(Number(number) - 1);
      if (source < 0) return _;
      return '{{steps.' + (source + 1) + '.output}}';
    }),
  );
}

export function WorkflowSteps({
  steps,
  onChange,
  webhook,
}: {
  steps: string[];
  onChange: (steps: string[]) => void;
  webhook: boolean;
}) {
  const inputs = useRef<Array<HTMLTextAreaElement | null>>([]);
  const sources = steps.map(
    (prompt) =>
      new Set(
        Array.from(prompt.matchAll(reference), (match) => Number(match[1]) - 1),
      ),
  );
  function change(i: number, value: string) {
    onChange(steps.map((step, j) => (i === j ? value : step)));
  }
  function insert(i: number, source: string) {
    const input = inputs.current[i];
    if (!input || !source) return;
    const token = '{{steps.' + source + '.output}}';
    const { selectionStart: start, selectionEnd: end, value } = input;
    change(i, value.slice(0, start) + token + value.slice(end));
    requestAnimationFrame(() => {
      input.focus();
      input.setSelectionRange(start + token.length, start + token.length);
    });
  }
  return (
    <fieldset className="grid min-w-0 gap-4">
      <legend className="mb-1 font-medium">Steps</legend>
      <p className="text-sm text-muted-foreground">
        Each step runs in the same thread. Insert a response to pass an earlier
        step’s final text into a prompt. Remove its references before deleting a
        step.
        {webhook && (
          <>
            {' '}
            Step 1 receives the request body at <code>{'{{payload}}'}</code> or
            at the end.
          </>
        )}
      </p>
      {steps.map((value, i) => {
        const blocked = sources.some((refs) => refs.has(i));
        return (
          <div
            key={i}
            className="grid min-w-0 gap-2 rounded-xl bg-card p-3 shadow-sm"
          >
            <div className="flex items-center gap-1">
              <span className="mr-auto text-sm font-medium">Step {i + 1}</span>
              {steps.length > 1 && (
                <>
                  <Button
                    type="button"
                    size="icon-sm"
                    variant="ghost"
                    aria-label={'Move step ' + (i + 1) + ' up'}
                    disabled={i === 0 || sources[i]!.has(i - 1)}
                    onClick={() => onChange(rearrange(steps, i, i - 1))}
                  >
                    <ArrowUp className="size-4" />
                  </Button>
                  <Button
                    type="button"
                    size="icon-sm"
                    variant="ghost"
                    aria-label={'Move step ' + (i + 1) + ' down'}
                    disabled={i === steps.length - 1 || sources[i + 1]!.has(i)}
                    onClick={() => onChange(rearrange(steps, i, i + 1))}
                  >
                    <ArrowDown className="size-4" />
                  </Button>
                  <Button
                    type="button"
                    size="icon-sm"
                    variant="ghost"
                    aria-label={'Remove step ' + (i + 1)}
                    disabled={blocked}
                    onClick={() => onChange(rearrange(steps, i, null))}
                  >
                    <Trash2 className="size-4" />
                  </Button>
                </>
              )}
            </div>
            <textarea
              ref={(el) => {
                inputs.current[i] = el;
              }}
              aria-label={'Step ' + (i + 1) + ' prompt'}
              className="min-h-24 w-full rounded-lg border border-input bg-background p-2 text-sm"
              required
              maxLength={i ? 16000 : undefined}
              value={value}
              onChange={(e) => change(i, e.target.value)}
              placeholder={
                i
                  ? 'What should the agent do next?'
                  : 'What should the agent do first?'
              }
            />
            {i > 0 && (
              <Select
                className="justify-self-start text-xs"
                aria-label={'Insert response into step ' + (i + 1)}
                value=""
                onChange={(e) => insert(i, e.target.value)}
              >
                <option disabled value="">
                  Insert response
                </option>
                {steps.slice(0, i).map((_, j) => (
                  <option key={j} value={j + 1}>
                    Step {j + 1} response
                  </option>
                ))}
              </Select>
            )}
          </div>
        );
      })}
      <Button
        type="button"
        className="justify-self-start"
        variant="outline"
        size="sm"
        disabled={steps.length >= 50}
        onClick={() => onChange([...steps, ''])}
      >
        <Plus className="size-4" />
        Add step
      </Button>
    </fieldset>
  );
}
