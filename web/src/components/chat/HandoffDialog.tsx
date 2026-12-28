import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { Send } from 'lucide-react';
import { api, unwrap } from '@/api/client';
import { ErrorText } from '@/components/Spinner';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';

/** Tells a teammate that a team agent's thread is theirs now. */
export function HandoffDialog({
  sessionId,
  sessionTitle,
  open,
  onOpenChange,
}: {
  sessionId: string;
  sessionTitle?: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const [handoffTarget, setHandoffTarget] = useState('');
  const [handoffNote, setHandoffNote] = useState('');
  const [handoffDone, setHandoffDone] = useState<string | null>(null);

  const sendHandoff = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/sessions/{sessionId}/handoff', {
          params: { path: { sessionId } },
          body: {
            target: handoffTarget.trim(),
            ...(handoffNote.trim() ? { note: handoffNote.trim() } : {}),
          },
        }),
      ),
    onSuccess: (res) => {
      setHandoffDone(res.message);
      setHandoffTarget('');
      setHandoffNote('');
    },
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] max-w-lg overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Send className="size-4" aria-hidden />
            Hand off to teammate
          </DialogTitle>
          <DialogDescription>
            {sessionTitle
              ? `Records in "${sessionTitle}" who takes over.`
              : 'Records in this thread who takes over.'}
          </DialogDescription>
        </DialogHeader>

        <div className="grid gap-2">
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (handoffTarget.trim()) sendHandoff.mutate();
            }}
            className="grid gap-2"
          >
            <div className="flex gap-2">
              <Input
                aria-label="Hand off to"
                placeholder="@teammate name or email"
                value={handoffTarget}
                onChange={(e) => setHandoffTarget(e.target.value)}
                className="h-8 flex-1 text-sm"
              />
              <Button
                type="submit"
                size="sm"
                variant="secondary"
                className="h-8"
                disabled={!handoffTarget.trim() || sendHandoff.isPending}
              >
                Hand off
              </Button>
            </div>
            <Input
              aria-label="Handoff note"
              placeholder="Optional note (e.g. Ready for your review on the diff)"
              value={handoffNote}
              onChange={(e) => setHandoffNote(e.target.value)}
              className="h-8 text-xs"
            />
          </form>
          <ErrorText error={sendHandoff.error} />
          {handoffDone && (
            <p role="status" className="text-xs text-success">
              {handoffDone}
            </p>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
