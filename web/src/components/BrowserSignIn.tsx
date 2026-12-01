import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { CheckCircle2, Copy, ExternalLink, Loader2 } from 'lucide-react';
import type { HarnessAuthFlow } from '@/api/queries';
import { ErrorText } from '@/components/Spinner';
import { Button, type ButtonProps } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';

/**
 * A harness's own browser sign-in (Antigravity: `agy acp --login`): the
 * server runs it and returns the provider's sign-in URL; the user opens it,
 * approves, and pastes back the code the provider shows.
 */
export function BrowserSignIn({
  label,
  title,
  start,
  submit,
  cancel,
  onCompleted,
  onDone,
  variant = 'outline',
}: {
  label: string;
  title: string;
  start: () => Promise<HarnessAuthFlow>;
  submit: (flowId: string, code: string) => Promise<HarnessAuthFlow>;
  cancel: (flowId: string) => Promise<unknown>;
  onCompleted: () => void;
  /** Called when the user closes the dialog after a completed sign-in. */
  onDone?: () => void;
  variant?: ButtonProps['variant'];
}) {
  const [flow, setFlow] = useState<HarnessAuthFlow | null>(null);
  const [code, setCode] = useState('');
  const [copied, setCopied] = useState(false);

  const begin = useMutation({
    mutationFn: start,
    onSuccess: (res) => {
      setCode('');
      setFlow(res);
      if (res.status === 'completed') onCompleted();
    },
  });
  const finish = useMutation({
    mutationFn: () => submit(flow!.flowId, code.trim()),
    onSuccess: (res) => {
      setFlow(res);
      if (res.status === 'completed') {
        setCode('');
        onCompleted();
      }
    },
  });
  const abort = useMutation({ mutationFn: cancel });

  const close = () => {
    if (flow?.status === 'waiting_for_code') abort.mutate(flow.flowId);
    if (flow?.status === 'completed') onDone?.();
    setFlow(null);
    setCode('');
    finish.reset();
    begin.reset();
  };

  return (
    <>
      <div>
        <Button
          type="button"
          size="sm"
          variant={variant}
          disabled={begin.isPending}
          onClick={() => begin.mutate()}
        >
          {begin.isPending && (
            <Loader2 className="mr-1.5 size-3.5 animate-spin" aria-hidden />
          )}
          {label}
        </Button>
      </div>
      <ErrorText error={begin.error} />

      {flow && (
        <Dialog open onOpenChange={(o) => !o && close()}>
          <DialogContent className="max-w-lg">
            <DialogHeader>
              <DialogTitle>{title}</DialogTitle>
              <DialogDescription>
                Open the Google sign-in link in your browser, approve access,
                and paste back the authorization code or callback URL.
              </DialogDescription>
            </DialogHeader>

            {flow.status === 'waiting_for_code' && flow.authorizationUrl && (
              <form
                className="grid gap-4"
                onSubmit={(e) => {
                  e.preventDefault();
                  finish.mutate();
                }}
              >
                <div className="grid gap-2">
                  <p className="text-sm font-medium">1. Open Google sign-in</p>
                  <div className="flex flex-wrap gap-2">
                    <a
                      href={flow.authorizationUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="pressable inline-flex h-8 items-center gap-1.5 rounded-md bg-primary px-3 text-sm font-medium text-primary-foreground hover:bg-primary/90"
                    >
                      Open Google sign-in
                      <ExternalLink className="size-3.5" aria-hidden />
                    </a>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        void navigator.clipboard?.writeText(
                          flow.authorizationUrl!,
                        );
                        setCopied(true);
                        setTimeout(() => setCopied(false), 2000);
                      }}
                    >
                      <Copy className="mr-1.5 size-3.5" aria-hidden />
                      {copied ? 'Copied' : 'Copy link'}
                    </Button>
                  </div>
                </div>

                <label className="grid gap-1.5 text-sm">
                  <span className="font-medium">
                    2. Paste authorization code or callback URL
                  </span>
                  <Input
                    autoFocus
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                    placeholder="Paste code or https://antigravity.google/oauth-callback?..."
                    autoComplete="off"
                    spellCheck={false}
                    required
                  />
                </label>

                <ErrorText error={finish.error} />

                <div className="flex justify-end gap-2">
                  <Button
                    type="button"
                    variant="ghost"
                    disabled={finish.isPending}
                    onClick={close}
                  >
                    Cancel
                  </Button>
                  <Button
                    type="submit"
                    disabled={finish.isPending || !code.trim()}
                  >
                    {finish.isPending && (
                      <Loader2
                        className="mr-1.5 size-3.5 animate-spin"
                        aria-hidden
                      />
                    )}
                    Complete sign-in
                  </Button>
                </div>
              </form>
            )}

            {flow.status === 'completed' && (
              <div className="grid gap-4">
                <p className="flex items-center gap-2 text-sm text-success">
                  <CheckCircle2 className="size-4 shrink-0" aria-hidden />
                  {flow.message ?? 'Signed in.'}
                </p>
                <div className="flex justify-end">
                  <Button onClick={close}>Done</Button>
                </div>
              </div>
            )}

            {flow.status === 'failed' && (
              <div className="grid gap-4">
                <p role="alert" className="text-sm text-destructive">
                  {flow.message ?? 'Sign-in failed.'}
                </p>
                <div className="flex justify-end gap-2">
                  <Button variant="ghost" onClick={close}>
                    Close
                  </Button>
                  <Button
                    disabled={begin.isPending}
                    onClick={() => begin.mutate()}
                  >
                    Try again
                  </Button>
                </div>
              </div>
            )}
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
